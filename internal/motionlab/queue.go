package motionlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"fitlog/internal/chatgpt"

	"github.com/jackc/pgx/v5"
)

type job struct {
	ID                string
	Kind              string
	Revision, Attempt int
	Token, Start      string
}
type event struct {
	Stage    string   `json:"stage"`
	Status   string   `json:"status"`
	Progress int      `json:"progress"`
	Files    []string `json:"files,omitempty"`
	Error    string   `json:"error_code,omitempty"`
	Done     bool     `json:"done,omitempty"`
}

var safeError = regexp.MustCompile(`^[a-z][a-z0-9_]{0,80}$`)

func validError(code string) string {
	if code == "" || safeError.MatchString(code) {
		return code
	}
	return "processing_error"
}

func (s *Service) claim(ctx context.Context, kind string) (job, error) {
	var j job
	j.Token = uuid()
	j.Kind = kind
	err := s.db.QueryRow(ctx, `WITH next AS (
 SELECT analysis_id,revision,kind FROM motion_jobs
 WHERE kind=$1 AND available_at<=now() AND (lease_until IS NULL OR lease_until<now())
 ORDER BY available_at,analysis_id LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE motion_jobs AS j SET token=$2,attempt=attempt+1,lease_until=now()+interval '30 seconds'
 FROM next WHERE (j.analysis_id,j.revision,j.kind)=(next.analysis_id,next.revision,next.kind)
 RETURNING j.analysis_id::text,j.revision,j.attempt,j.start_stage`, kind, j.Token).Scan(&j.ID, &j.Revision, &j.Attempt, &j.Start)
	return j, err
}

// Lock the analysis before its job for every publication, edit and cancellation.
func (s *Service) owned(ctx context.Context, tx pgx.Tx, j job) (Analysis, error) {
	a, err := scan(tx.QueryRow(ctx, "SELECT "+columns+" FROM motion_analyses WHERE id=$1 AND revision=$2 FOR UPDATE", j.ID, j.Revision))
	if err != nil {
		return a, err
	}
	var n int
	err = tx.QueryRow(ctx, `SELECT 1 FROM motion_jobs WHERE analysis_id=$1 AND revision=$2 AND kind=$3 AND token=$4 AND lease_until>now() FOR UPDATE`, j.ID, j.Revision, j.Kind, j.Token).Scan(&n)
	return a, err
}
func (s *Service) applyEvent(ctx context.Context, j job, e event) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	a, err := s.owned(ctx, tx, j)
	if err != nil {
		return err
	}
	if _, ok := a.Stages[e.Stage]; !ok || (j.Kind == "report") != (e.Stage == "report") {
		return errInput
	}
	switch e.Status {
	case "running", "succeeded", "failed", "skipped":
	default:
		return errInput
	}
	if e.Progress < 0 || e.Progress > 100 {
		return errInput
	}
	for _, name := range e.Files {
		if artifacts[name] != e.Stage || e.Status != "succeeded" {
			return errInput
		}
		info, err := os.Lstat(filepath.Join(s.dir(a.ID), j.Token, name))
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return errInput
		}
		a.paths[name] = j.Token
	}
	if e.Status == "succeeded" {
		e.Progress = 100
		for name, st := range artifacts {
			if st == e.Stage && a.paths[name] != j.Token {
				return fmt.Errorf("%w: missing stage file %s", errInput, name)
			}
		}
	}
	if e.Stage == "metrics" && e.Status == "succeeded" {
		f, err := os.Open(filepath.Join(s.dir(a.ID), j.Token, "result.json"))
		if err != nil {
			return err
		}
		var result struct {
			Summary struct {
				Review bool `json:"needs_review"`
			} `json:"summary"`
			Reps   *[]json.RawMessage `json:"repetitions"`
			Frames []struct {
				T float64 `json:"motion_time_s"`
			} `json:"frames"`
		}
		err = json.NewDecoder(io.LimitReader(f, 64<<20)).Decode(&result)
		_ = f.Close()
		if err != nil {
			return err
		}
		if result.Summary.Review && e.Error == "" {
			e.Error = "tracking_needs_review"
		}
		if result.Reps != nil {
			count := len(*result.Reps)
			a.RepCount = &count
		}
		if len(result.Frames) > 0 {
			end := result.Frames[len(result.Frames)-1].T
			a.ClipEnd = &end
		}
	}
	state := a.Stages[e.Stage]
	now := time.Now().UTC()
	if state.Started == nil || state.Attempt != j.Attempt {
		state.Started = &now
	}
	state.Status = e.Status
	state.Progress = e.Progress
	state.Attempt = j.Attempt
	state.Error = validError(e.Error)
	if e.Status != "running" {
		elapsed := now.Sub(*state.Started).Milliseconds()
		state.Finished = &now
		state.Milliseconds = &elapsed
	}
	a.Stages[e.Stage] = state
	if e.Stage == "metrics" && e.Status == "succeeded" && a.AI && a.Stages["report"].Status == "pending" {
		if err = enqueue(ctx, tx, a.ID, a.Revision, "report"); err != nil {
			return err
		}
	}
	a.Status = statusOf(a.Stages)
	if err = save(ctx, tx, a); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	if state.Finished != nil {
		slog.Info("motion stage finished", "analysis_id", j.ID, "revision", j.Revision, "stage", e.Stage, "status", state.Status, "elapsed_ms", *state.Milliseconds, "attempt", j.Attempt, "error_code", state.Error, "pipeline_version", pipelineVersion)
	}
	return nil
}
func (s *Service) complete(ctx context.Context, j job, code string, transient bool) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	a, err := s.owned(ctx, tx, j)
	if err != nil {
		return err
	}
	condition := ` WHERE analysis_id=$1 AND revision=$2 AND kind=$3 AND token=$4`
	if transient && j.Attempt < 3 {
		_, err = tx.Exec(ctx, `UPDATE motion_jobs SET token=NULL,lease_until=NULL,available_at=now()+($5*interval '3 seconds')`+condition, j.ID, j.Revision, j.Kind, j.Token, j.Attempt)
		if err != nil {
			return err
		}
		for name, st := range a.Stages {
			if (name == "report") == (j.Kind == "report") && st.Status == "running" {
				a.Stages[name] = stage{Status: "pending"}
			}
		}
	} else {
		_, err = tx.Exec(ctx, "DELETE FROM motion_jobs"+condition, j.ID, j.Revision, j.Kind, j.Token)
		if err != nil {
			return err
		}
		if j.Kind == "cv" && code != "" && a.Stages["metrics"].Status == "succeeded" && a.Stages["motion"].Status == "succeeded" {
			metrics := a.Stages["metrics"]
			metrics.Error = validError(code)
			a.Stages["metrics"] = metrics
			code = ""
		}
		for _, st := range a.Stages {
			if st.Status == "failed" && st.Error == code {
				code = ""
				break
			}
		}
		// A transport failure may interrupt the worker before it emits a stage failure.
		// Leave the independent report job alone if metrics have already been published.
		for _, name := range stageOrder {
			if (name == "report") != (j.Kind == "report") {
				continue
			}
			st := a.Stages[name]
			if st.Status != "pending" && st.Status != "running" {
				continue
			}
			st.Status = "skipped"
			if code != "" {
				st.Status = "failed"
				st.Error = validError(code)
				code = ""
			}
			a.Stages[name] = st
		}
		if j.Kind == "cv" && a.Stages["metrics"].Status != "succeeded" && a.Stages["report"].Status == "pending" {
			a.Stages["report"] = stage{Status: "skipped", Error: "metrics_unavailable"}
		}
	}
	a.Status = statusOf(a.Stages)
	if err = save(ctx, tx, a); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (s *Service) heartbeat(ctx context.Context, cancel context.CancelFunc, j job, done chan struct{}) {
	defer close(done)
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			tag, err := s.db.Exec(ctx, `UPDATE motion_jobs SET lease_until=now()+interval '30 seconds' WHERE analysis_id=$1 AND revision=$2 AND kind=$3 AND token=$4 AND lease_until>now()`, j.ID, j.Revision, j.Kind, j.Token)
			if err != nil || tag.RowsAffected() != 1 {
				cancel()
				return
			}
		}
	}
}
func (s *Service) prepare(ctx context.Context, j *job) (Analysis, string, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Analysis{}, "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	a, err := s.owned(ctx, tx, *j)
	if err != nil {
		return a, "", err
	}
	// Resume at the first unpublished stage after a worker crash. A report might
	// already be queued from this revision's metrics.
	if j.Attempt > 1 && j.Kind == "report" && a.Stages["report"].Status == "succeeded" {
		j.Start = ""
		return a, "", tx.Commit(ctx)
	}
	if j.Attempt > 1 && j.Kind == "cv" {
		j.Start = ""
		for _, name := range stageOrder[:4] {
			state := a.Stages[name].Status
			if state == "failed" {
				break
			}
			if state == "pending" || state == "running" {
				j.Start = name
				break
			}
		}
		if j.Start == "" {
			return a, "", tx.Commit(ctx)
		}
	}
	dir := filepath.Join(s.dir(a.ID), j.Token)
	if err = os.Mkdir(dir, 0700); err != nil {
		return a, "", err
	}
	for name, token := range a.paths {
		// Worker recomputes missing stages in its own directory. Link only immutable
		// upstream inputs: opening an output for writing must never alter a prior revision.
		if !inputFor(j.Start, name) {
			continue
		}
		if artifacts[name] == "" || !validID.MatchString(token) {
			return a, "", errInput
		}
		if err = os.Link(filepath.Join(s.dir(a.ID), token, name), filepath.Join(dir, name)); err != nil {
			return a, "", err
		}
	}
	if j.Kind == "report" {
		var token string
		err = tx.QueryRow(ctx, `SELECT files->>'report.json' FROM motion_revisions WHERE analysis_id=$1 AND files ? 'report.json' ORDER BY revision DESC LIMIT 1`, a.ID).Scan(&token)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return a, "", err
		}
		if validID.MatchString(token) {
			if err = os.Link(filepath.Join(s.dir(a.ID), token, "report.json"), filepath.Join(dir, "report.json")); err != nil {
				return a, "", err
			}
		}
	}
	return a, dir, tx.Commit(ctx)
}
func inputFor(start, name string) bool {
	st := artifacts[name]
	switch start {
	case "pose":
		return st == "normalize"
	case "metrics":
		return st == "normalize" || st == "pose"
	case "motion":
		return st == "normalize" || st == "pose" || st == "metrics"
	case "report":
		return name == "result.json" || name == "proxy.mp4"
	}
	return false
}
func (s *Service) process(parent context.Context, j job, cv *workerProcess) {
	ctx, cancel := context.WithTimeout(parent, 12*time.Minute)
	defer cancel()
	stopped := make(chan struct{})
	go s.heartbeat(ctx, cancel, j, stopped)
	defer func() { cancel(); <-stopped }()
	started := time.Now()
	log := slog.With("analysis_id", j.ID, "revision", j.Revision, "stage", j.Start, "attempt", j.Attempt, "pipeline_version", pipelineVersion)
	code := ""
	transient := true
	a, dir, err := s.prepare(ctx, &j)
	if err == nil && j.Attempt > 3 {
		err = errors.New("attempt limit")
		code = "attempt_limit"
		transient = false
	}
	if err == nil && j.Start != "" {
		opt, _ := json.Marshal(a.Options)
		if j.Kind == "report" {
			err = s.applyEvent(ctx, j, event{Stage: "report", Status: "running"})
			if err == nil {
				if s.report == nil {
					err = chatgpt.ErrReconnect
					code = "chatgpt_reconnect"
					transient = false
				} else {
					var reportOwner int64
					err = s.db.QueryRow(ctx, `INSERT INTO motion_report_usage(owner_id,attempts) SELECT owner_id,1 FROM motion_analyses WHERE id=$1
      ON CONFLICT (owner_id,usage_date) DO UPDATE SET attempts=motion_report_usage.attempts+1 WHERE motion_report_usage.attempts<$2 RETURNING owner_id`, a.ID, s.reportLimit).Scan(&reportOwner)
					if errors.Is(err, pgx.ErrNoRows) {
						code = "report_daily_limit"
						transient = false
					}
					if err == nil {
						err = s.report(ctx, reportOwner, dir, opt)
						switch {
						case errors.Is(err, chatgpt.ErrReconnect):
							code, transient = "chatgpt_reconnect", false
						case errors.Is(err, chatgpt.ErrUsageLimit):
							code, transient = "chatgpt_plan_limit", false
						}
					}
				}
			}
			if err == nil {
				err = s.applyEvent(ctx, j, event{Stage: "report", Status: "succeeded", Files: []string{"report.json"}})
			}
		} else {
			req := workerInput{Input: filepath.Join(s.dir(a.ID), "original"), Output: dir, Stage: j.Start, Options: opt, Assets: filepath.Join(s.root, "assets")}
			var final event
			final, err = cv.run(ctx, req, func(e event) error { return s.applyEvent(ctx, j, e) })
			if err == nil && final.Error != "" {
				code = validError(final.Error)
				transient = false
			}
		}
	}
	if parent.Err() != nil {
		return
	} // On shutdown the lease expires for recovery.
	if err != nil && code == "" {
		code = "worker_unavailable"
		if j.Kind == "report" {
			code = "report_unavailable"
		}
		if ctx.Err() == context.DeadlineExceeded {
			code = "processing_timeout"
		}
	}
	finishCtx, finishCancel := context.WithTimeout(parent, 5*time.Second)
	defer finishCancel()
	if e := s.complete(finishCtx, j, code, transient && err != nil); e != nil && !errors.Is(e, pgx.ErrNoRows) {
		log.Error("motion job publication failed")
	}
	log.Info("motion job finished", "elapsed_ms", time.Since(started).Milliseconds(), "error_code", code)
}
func (s *Service) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, kind := range []string{"cv", "report"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cv := &workerProcess{}
			defer cv.stop()
			for ctx.Err() == nil {
				j, err := s.claim(ctx, kind)
				if err == nil {
					s.process(ctx, j, cv)
					continue
				}
				if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
					slog.Warn("motion queue unavailable", "kind", kind)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			s.collectDeleted(ctx)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
		}
	}()
	wg.Wait()
}
func (s *Service) collectDeleted(ctx context.Context) {
	_, _ = s.db.Exec(ctx, "DELETE FROM motion_report_usage WHERE usage_date < CURRENT_DATE - 2")
	rows, err := s.db.Query(ctx, "SELECT id::text FROM motion_file_cleanup LIMIT 200")
	if err != nil {
		return
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return
	}
	for _, id := range ids {
		if validID.MatchString(id) && os.RemoveAll(s.dir(id)) == nil {
			_, _ = s.db.Exec(ctx, "DELETE FROM motion_file_cleanup WHERE id=$1", id)
		}
	}
	// Recover uploads interrupted before database commit and failed worker outputs
	// from analyses removed during a crash. Never touch in-flight uploads.
	entries, err := os.ReadDir(filepath.Join(s.root, "analyses"))
	if err != nil {
		return
	}
	for _, entry := range entries {
		id := entry.Name()
		if !validID.MatchString(id) || !entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil || time.Since(info.ModTime()) < 24*time.Hour {
			continue
		}
		var exists bool
		err = s.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM motion_analyses WHERE id=$1)", id).Scan(&exists)
		if err == nil && !exists {
			_ = os.RemoveAll(s.dir(id))
		}
	}
}
