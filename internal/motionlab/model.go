// Package motionlab coordinates owner-scoped video analyses and private artifacts.
package motionlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const pipelineVersion = "pulldown-v1"
const defaultMaxBytes = 250 << 20

type ReportFunc func(context.Context, int64, string, json.RawMessage) error
type Service struct {
	db           *pgxpool.Pool
	root         string
	report       ReportFunc
	maxBytes     int64
	reportLimit  int
	inferenceFPS int
	uploadSlots  chan struct{}
}

func New(db *pgxpool.Pool, root string, report ReportFunc) (*Service, error) {
	p, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Join(p, "analyses"), 0700); err != nil {
		return nil, err
	}
	maxBytes := int64(defaultMaxBytes)
	if raw := os.Getenv("MOTION_LAB_MAX_BYTES"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 1 || n > 1<<30 {
			return nil, errors.New("MOTION_LAB_MAX_BYTES must be between 1 and 1073741824")
		}
		maxBytes = n
	}
	limit := 12
	if raw := os.Getenv("MOTION_LAB_REPORTS_PER_DAY"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 1000 {
			return nil, errors.New("MOTION_LAB_REPORTS_PER_DAY must be 1..1000")
		}
		limit = n
	}
	fps := 15
	if v := os.Getenv("MOTION_LAB_FPS"); v != "" {
		n, e := strconv.Atoi(v)
		if e != nil || n != 15 && n != 30 {
			return nil, errors.New("MOTION_LAB_FPS must be 15 or 30")
		}
		fps = n
	}
	return &Service{inferenceFPS: fps, db: db, root: p, report: report, maxBytes: maxBytes, reportLimit: limit, uploadSlots: make(chan struct{}, 2)}, nil
}

type Rep struct {
	Start float64 `json:"start_s"`
	Turn  float64 `json:"turn_s"`
	End   float64 `json:"end_s"`
}
type Options struct {
	InferenceFPS    int    `json:"inference_fps,omitempty"`
	ProfileVersion  string `json:"profile_version,omitempty"`
	RigID           string `json:"rig_id,omitempty"`
	PipelineVersion string `json:"pipeline_version,omitempty"`

	Exercise  string   `json:"exercise_id"`
	Camera    string   `json:"camera_view"`
	Declared  *int     `json:"declared_reps,omitempty"`
	Weight    *float64 `json:"weight_kg,omitempty"`
	RIR       *float64 `json:"rir,omitempty"`
	TrimStart *float64 `json:"trim_start_s,omitempty"`
	TrimEnd   *float64 `json:"trim_end_s,omitempty"`
	AthleteX  *float64 `json:"athlete_x,omitempty"`
	AthleteY  *float64 `json:"athlete_y,omitempty"`
	AI        bool     `json:"ai_enabled"`
	Frames    bool     `json:"allow_ai_frames"`
	Reps      *[]Rep   `json:"repetitions,omitempty"`
}
type stage struct {
	Started      *time.Time `json:"started_at,omitempty"`
	Finished     *time.Time `json:"finished_at,omitempty"`
	Milliseconds *int64     `json:"elapsed_ms,omitempty"`
	Attempt      int        `json:"attempt,omitempty"`
	Status       string     `json:"status"`
	Progress     int        `json:"progress"`
	Error        string     `json:"error_code,omitempty"`
}

var stageOrder = []string{"normalize", "pose", "metrics", "motion", "report"}
var artifacts = map[string]string{
	"preview.jpg": "normalize", "proxy.mp4": "normalize", "timeline.json": "normalize", "raw.json": "pose", "result.json": "metrics",
	"motion.json": "motion", "rig.bin": "motion", "report.json": "report",
}
var assets = map[string]bool{"rig-manifest.json": true, "surface.bin": true, "hair.bin": true, "eyes.bin": true, "shoes.bin": true, "handle.bin": true, "bench.bin": true, "tower.bin": true, "bottom.bin": true, "bones.bin": true, "muscles.bin": true, "ATTRIBUTION.md": true, "LICENSE.md": true, "README.txt": true, "three.license": true, "CHANGES.txt": true}

type Analysis struct {
	Options
	ID       string           `json:"id"`
	RepCount *int             `json:"rep_count"`
	ClipEnd  *float64         `json:"clip_end_s,omitempty"`
	Set      *int64           `json:"workout_set_id"`
	Created  time.Time        `json:"created_at"`
	Revision int              `json:"revision"`
	Status   string           `json:"status"`
	Stages   map[string]stage `json:"stages"`
	Files    []string         `json:"files"`
	Error    string           `json:"error_code,omitempty"`
	paths    map[string]string
}

var errConflict = errors.New("state conflict")
var errInput = errors.New("invalid request")

const columns = "id::text,workout_set_id,created_at,revision,status,options,stages,files,rep_count,clip_end_s"

func scan(row pgx.Row) (Analysis, error) {
	var a Analysis
	err := row.Scan(&a.ID, &a.Set, &a.Created, &a.Revision, &a.Status, &a.Options, &a.Stages, &a.paths, &a.RepCount, &a.ClipEnd)
	if err != nil {
		return a, err
	}
	a.Files = make([]string, 0, len(a.paths))
	for name := range a.paths {
		a.Files = append(a.Files, name)
	}
	sort.Strings(a.Files)
	for _, key := range stageOrder {
		if a.Stages[key].Error != "" {
			a.Error = a.Stages[key].Error
			break
		}
	}
	return a, nil
}
func (s *Service) get(ctx context.Context, owner int64, id string) (Analysis, error) {
	return scan(s.db.QueryRow(ctx, "SELECT "+columns+" FROM motion_analyses WHERE owner_id=$1 AND id=$2", owner, id))
}
func (s *Service) locked(ctx context.Context, tx pgx.Tx, owner int64, id string) (Analysis, error) {
	return scan(tx.QueryRow(ctx, "SELECT "+columns+" FROM motion_analyses WHERE owner_id=$1 AND id=$2 FOR UPDATE", owner, id))
}
func (s *Service) dir(id string) string { return filepath.Join(s.root, "analyses", id) }
func stagesFrom(a *Analysis, start string) {
	pending := false
	for _, name := range stageOrder {
		if name == start {
			pending = true
		}
		if !pending || start == "motion" && name == "report" {
			continue
		}
		st := stage{Status: "pending"}
		if name == "report" && !a.AI {
			st.Status = "skipped"
		}
		a.Stages[name] = st
		if name == "metrics" {
			a.RepCount = nil
			a.ClipEnd = nil
		}
		for f := range a.paths {
			if artifacts[f] == name {
				delete(a.paths, f)
			}
		}
	}
}
func statusOf(stages map[string]stage) string {
	usable := stages["metrics"].Status == "succeeded"
	done := true
	running := false
	failed := false
	for _, name := range stageOrder {
		switch stages[name].Status {
		case "running":
			done = false
			running = true
		case "pending":
			done = false
		case "failed":
			failed = true
		}
	}
	switch {
	case done && !failed && stages["motion"].Status == "succeeded" && stages["metrics"].Error == "":
		return "completed"
	case usable:
		return "partial"
	case failed && stages["normalize"].Status == "succeeded":
		return "partial"
	case failed:
		return "failed"
	case running || stages["normalize"].Status == "succeeded":
		return "processing"
	default:
		return "queued"
	}
}
func save(ctx context.Context, tx pgx.Tx, a Analysis) error {
	_, err := tx.Exec(ctx, `UPDATE motion_analyses SET workout_set_id=$2,revision=$3,status=$4,options=$5,stages=$6,files=$7,rep_count=$8,clip_end_s=$9,updated_at=now() WHERE id=$1`, a.ID, a.Set, a.Revision, a.Status, a.Options, a.Stages, a.paths, a.RepCount, a.ClipEnd)
	return err
}
func enqueue(ctx context.Context, tx pgx.Tx, id string, rev int, start string) error {
	kind := "cv"
	if start == "report" {
		kind = "report"
	}
	_, err := tx.Exec(ctx, `INSERT INTO motion_jobs(analysis_id,revision,kind,start_stage) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, id, rev, kind, start)
	return err
}
func checkLink(ctx context.Context, tx pgx.Tx, owner int64, id *int64, opts *Options) error {
	if id == nil {
		return nil
	}
	var name string
	var declared *int
	var weight, rir *float64
	err := tx.QueryRow(ctx, `SELECT e.name,t.actual_reps,t.actual_weight_kg,t.actual_rir FROM training_sets t JOIN training_session_exercises e ON e.id=t.session_exercise_id JOIN training_sessions s ON s.id=e.session_id WHERE s.owner_id=$1 AND t.id=$2 AND (t.completed_at IS NOT NULL OR t.actual_reps IS NOT NULL) FOR KEY SHARE OF t`, owner, *id).Scan(&name, &declared, &weight, &rir)
	if err != nil {
		return err
	}
	if opts != nil {
		if opts.Weight == nil {
			opts.Weight = weight
		}
		if opts.Declared == nil {
			opts.Declared = declared
		}
		if opts.RIR == nil {
			opts.RIR = rir
		}
	}
	if !supportedPulldown(name) {
		return fmt.Errorf("%w: unsupported set exercise", errInput)
	}
	return nil
}

func supportedPulldown(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "lat_pulldown_wide" {
		return true
	}
	n = strings.Join(strings.Fields(strings.NewReplacer("-", " ", "_", " ", ".", " ", "ё", "е").Replace(n)), " ")
	for _, bad := range []string{"узк", "обратн", "параллельн", "за голов", "одной рукой", "нейтральн", "narrow", "reverse", "neutral", "behind", "close grip"} {
		if strings.Contains(n, bad) {
			return false
		}
	}
	for _, exercise := range []string{"тяга верхнего блока", "тяга вертикального блока", "вертикальная тяга", "lat pulldown", "lat pull down"} {
		if strings.Contains(n, exercise) {
			return true
		}
	}
	return n == "pulldown" || n == "pull down"
}
