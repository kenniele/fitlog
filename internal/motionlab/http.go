package motionlab

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

var validID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

func uuid() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
func jsonReply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func respond(w http.ResponseWriter, status int, data any) {
	jsonReply(w, status, map[string]any{"data": data})
}
func fail(w http.ResponseWriter, err error) {
	status, code := 500, "internal_error"
	var large *http.MaxBytesError
	switch {
	case errors.As(err, &large):
		status, code = 413, "video_too_large"
	case errors.Is(err, pgx.ErrNoRows), errors.Is(err, os.ErrNotExist):
		status, code = 404, "not_found"
	case errors.Is(err, errConflict):
		status, code = 409, "revision_or_stage_conflict"
	case errors.Is(err, errInput):
		status, code = 422, "invalid_motion_input"
	}
	jsonReply(w, status, map[string]any{"error": map[string]string{"code": code, "message": code}})
}
func parseBody(w http.ResponseWriter, r *http.Request, target any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return errInput
	}
	if dec.Decode(new(any)) != io.EOF {
		return errInput
	}
	return nil
}
func (s *Service) Handler(owner int64) http.Handler {
	rt := chi.NewRouter()
	rt.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			next.ServeHTTP(w, r)
		})
	})
	rt.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		h, err := s.health(r.Context(), owner)
		if err != nil {
			fail(w, err)
			return
		}
		respond(w, 200, h)
	})
	rt.Get("/profiles", func(w http.ResponseWriter, r *http.Request) { respond(w, 200, profiles) })
	rt.Get("/assets/{name}", func(w http.ResponseWriter, r *http.Request) {
		n := chi.URLParam(r, "name")
		if !assets[n] {
			fail(w, pgx.ErrNoRows)
			return
		}
		if r.URL.Query().Get("v") == "kinetic-pulldown-v1" {
			w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "private, max-age=3600")
		}
		s.serve(w, r, filepath.Join(s.root, "assets"), n)
	})
	rt.Get("/reference/files/{name}", func(w http.ResponseWriter, r *http.Request) {
		n := chi.URLParam(r, "name")
		if n != "rig.bin" && n != "motion.json" && n != "result.json" && n != "proxy.mp4" {
			fail(w, pgx.ErrNoRows)
			return
		}
		s.serve(w, r, filepath.Join(s.root, "reference"), n)
	})
	rt.Post("/analyses", func(w http.ResponseWriter, r *http.Request) { s.create(w, r, owner) })
	rt.Get("/analyses", func(w http.ResponseWriter, r *http.Request) { s.list(w, r, owner) })
	rt.Route("/analyses/{id}", func(group chi.Router) {
		group.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !validID.MatchString(chi.URLParam(r, "id")) {
					fail(w, pgx.ErrNoRows)
					return
				}
				next.ServeHTTP(w, r)
			})
		})
		group.Get("/", func(w http.ResponseWriter, r *http.Request) {
			a, err := s.get(r.Context(), owner, chi.URLParam(r, "id"))
			if err != nil {
				fail(w, err)
				return
			}
			respond(w, 200, a)
		})
		group.Get("/files/{name}", func(w http.ResponseWriter, r *http.Request) {
			a, err := s.get(r.Context(), owner, chi.URLParam(r, "id"))
			if err != nil {
				fail(w, err)
				return
			}
			n := chi.URLParam(r, "name")
			attempt, ok := a.paths[n]
			if !ok || artifacts[n] == "" || !validID.MatchString(attempt) {
				fail(w, pgx.ErrNoRows)
				return
			}
			s.serve(w, r, filepath.Join(s.dir(a.ID), attempt), n)
		})
		group.Get("/events", func(w http.ResponseWriter, r *http.Request) {
			sent := false
			events := time.NewTicker(2 * time.Second)
			defer events.Stop()
			flusher, ok := w.(http.Flusher)
			if !ok {
				fail(w, errConflict)
				return
			}
			for {
				a, err := s.get(r.Context(), owner, chi.URLParam(r, "id"))
				if err != nil {
					if !sent {
						fail(w, err)
					}
					return
				}
				sent = true
				w.Header().Set("Content-Type", "text/event-stream")
				b, _ := json.Marshal(a)
				if _, err = fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
					return
				}
				flusher.Flush()
				active := false
				for _, stage := range a.Stages {
					if stage.Status == "pending" || stage.Status == "running" {
						active = true
						break
					}
				}
				if !active {
					return
				}
				select {
				case <-r.Context().Done():
					return
				case <-events.C:
				}
			}
		})
		group.Delete("/", func(w http.ResponseWriter, r *http.Request) {
			id := chi.URLParam(r, "id")
			tag, err := s.db.Exec(r.Context(), "DELETE FROM motion_analyses WHERE owner_id=$1 AND id=$2", owner, id)
			if err != nil {
				fail(w, err)
				return
			}
			if tag.RowsAffected() != 1 {
				fail(w, pgx.ErrNoRows)
				return
			}
			if err = os.RemoveAll(s.dir(id)); err != nil {
				fail(w, err)
				return
			}
			w.WriteHeader(204)
		})
		for path, method := range map[string]string{"link": "PATCH", "cancel": "POST", "retry": "POST", "segmentation": "PATCH"} {
			group.MethodFunc(method, "/"+path, func(w http.ResponseWriter, r *http.Request) { s.change(w, r, owner, path) })
		}
	})
	return rt
}
func (s *Service) serve(w http.ResponseWriter, r *http.Request, dir, name string) {
	f, err := os.OpenInRoot(dir, name)
	if err != nil {
		fail(w, err)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		fail(w, pgx.ErrNoRows)
		return
	}
	typ := mime.TypeByExtension(filepath.Ext(name))
	if typ == "" {
		typ = "application/octet-stream"
	}
	w.Header().Set("Content-Type", typ)
	http.ServeContent(w, r, name, info.ModTime(), f)
}
func uploadOptions(values map[string]string) (Options, *int64, error) {
	opts := Options{Exercise: values["exercise_id"], Camera: values["camera_view"]}
	if opts.Camera == "" {
		opts.Camera = "unknown"
	}
	profile, ok := lookupProfile(opts.Exercise)
	if !ok {
		return opts, nil, errInput
	}
	opts.RigID = profile.Rig
	opts.ProfileVersion = profile.Version
	opts.PipelineVersion = pipelineVersion
	switch opts.Camera {
	case "unknown", "side", "front", "rear", "oblique", "back", "lateral", "diagonal":
	default:
		return opts, nil, errInput
	}
	for key, dst := range map[string]*bool{"ai_enabled": &opts.AI, "allow_ai_frames": &opts.Frames} {
		if raw := values[key]; raw != "" {
			v, err := strconv.ParseBool(raw)
			if err != nil {
				return opts, nil, errInput
			}
			*dst = v
		}
	}
	if opts.Frames && !opts.AI {
		return opts, nil, errInput
	}
	for k, dst := range map[string]**float64{"weight_kg": &opts.Weight, "rir": &opts.RIR, "trim_start_s": &opts.TrimStart, "trim_end_s": &opts.TrimEnd, "athlete_x": &opts.AthleteX, "athlete_y": &opts.AthleteY} {
		if raw := values[k]; raw != "" {
			v, err := strconv.ParseFloat(raw, 64)
			if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
				return opts, nil, errInput
			}
			*dst = &v
		}
	}
	if (opts.AthleteX == nil) != (opts.AthleteY == nil) || opts.AthleteX != nil && (*opts.AthleteX > 1 || *opts.AthleteY > 1) || opts.TrimEnd != nil && (*opts.TrimEnd <= 0 || opts.TrimStart != nil && *opts.TrimEnd <= *opts.TrimStart) {
		return opts, nil, errInput
	}
	if v := values["declared_reps"]; v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 1000 {
			return opts, nil, errInput
		}
		opts.Declared = &n
	}
	if v := values["workout_set_id"]; v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			return opts, nil, errInput
		}
		return opts, &n, nil
	}
	return opts, nil, nil
}
func (s *Service) readUpload(w http.ResponseWriter, r *http.Request, dir string) (Options, *int64, string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, s.maxBytes+(64<<10))
	mr, err := r.MultipartReader()
	if err != nil {
		return Options{}, nil, "", errInput
	}
	fields := map[string]string{}
	hash := sha256.New()
	video := false
	for {
		p, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var large *http.MaxBytesError
			if errors.As(err, &large) {
				return Options{}, nil, "", err
			}
			return Options{}, nil, "", errInput
		}
		k := p.FormName()
		if k != "video" {
			if _, exists := fields[k]; exists || len(fields) >= 24 || k == "" || p.FileName() != "" {
				return Options{}, nil, "", errInput
			}
			b, err := io.ReadAll(io.LimitReader(p, 1025))
			if err != nil {
				return Options{}, nil, "", err
			}
			if len(b) > 1024 {
				return Options{}, nil, "", errInput
			}
			fields[k] = string(b)
			continue
		}
		if video {
			return Options{}, nil, "", errInput
		}
		video = true
		f, err := os.OpenFile(filepath.Join(dir, "original"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if err != nil {
			return Options{}, nil, "", err
		}
		n, err := io.Copy(io.MultiWriter(hash, f), io.LimitReader(p, s.maxBytes+1))
		closeErr := f.Close()
		if err != nil {
			return Options{}, nil, "", err
		}
		if closeErr != nil {
			return Options{}, nil, "", closeErr
		}
		if n > s.maxBytes {
			return Options{}, nil, "", &http.MaxBytesError{Limit: s.maxBytes}
		}
		// FFprobe in the isolated worker performs full stream/codec validation.
		f, err = os.Open(filepath.Join(dir, "original"))
		if err != nil {
			return Options{}, nil, "", err
		}
		var head [12]byte
		_, err = io.ReadFull(f, head[:])
		_ = f.Close()
		if err != nil || string(head[4:8]) != "ftyp" {
			return Options{}, nil, "", errInput
		}
	}
	if !video {
		return Options{}, nil, "", errInput
	}
	opts, set, err := uploadOptions(fields)
	return opts, set, hex.EncodeToString(hash.Sum(nil)), err
}
func (s *Service) create(w http.ResponseWriter, r *http.Request, owner int64) {
	select {
	case s.uploadSlots <- struct{}{}:
		defer func() { <-s.uploadSlots }()
	default:
		jsonReply(w, 429, map[string]any{"error": map[string]string{"code": "uploads_busy", "message": "uploads_busy"}})
		return
	}
	id := uuid()
	dir := s.dir(id)
	if err := os.Mkdir(dir, 0700); err != nil {
		fail(w, err)
		return
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dir)
		}
	}()
	opts, set, hash, err := s.readUpload(w, r, dir)
	if err != nil {
		fail(w, err)
		return
	}
	ctx := r.Context()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err = checkLink(ctx, tx, owner, set, &opts); err != nil {
		fail(w, err)
		return
	}
	opts.InferenceFPS = s.inferenceFPS
	payload, _ := json.Marshal([]any{pipelineVersion, opts, set, hash})
	finger := fmt.Sprintf("%x", sha256.Sum256(payload))
	a := Analysis{Options: opts, Stages: map[string]stage{}}
	stagesFrom(&a, "normalize")
	var actual string
	err = tx.QueryRow(ctx, `INSERT INTO motion_analyses(id,owner_id,workout_set_id,fingerprint,options,stages) VALUES($1,$2,$3,$4,$5,$6)
 ON CONFLICT(owner_id,fingerprint) DO UPDATE SET fingerprint=EXCLUDED.fingerprint RETURNING id::text`, id, owner, set, finger, opts, a.Stages).Scan(&actual)
	if err == nil && actual == id {
		err = enqueue(ctx, tx, id, 1, "normalize")
	}
	if err != nil {
		fail(w, err)
		return
	}
	if err = tx.Commit(ctx); err != nil { // An ambiguous commit must not erase a possibly referenced upload.
		keep = true
		fail(w, err)
		return
	}
	keep = actual == id
	result, err := s.get(ctx, owner, actual)
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 202, result)
}
func (s *Service) list(w http.ResponseWriter, r *http.Request, owner int64) {
	q := r.URL.Query()
	page, size := 1, 25
	var err error
	if q.Has("page") {
		page, err = strconv.Atoi(q.Get("page"))
		if err != nil || page < 1 || page > 1000000 {
			fail(w, errInput)
			return
		}
	}
	if q.Has("page_size") {
		size, err = strconv.Atoi(q.Get("page_size"))
		if err != nil || size < 1 || size > 100 {
			fail(w, errInput)
			return
		}
	}
	rows, err := s.db.Query(r.Context(), "SELECT "+columns+` FROM motion_analyses WHERE owner_id=$1 AND ($2='' OR options->>'exercise_id'=$2) AND ($3='' OR status=$3) AND ($4='' OR workout_set_id::text=$4) ORDER BY created_at DESC,id LIMIT $5 OFFSET $6`, owner, q.Get("exercise_id"), q.Get("status"), q.Get("workout_set_id"), size, (page-1)*size)
	if err != nil {
		fail(w, err)
		return
	}
	defer rows.Close()
	items := []Analysis{}
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			fail(w, err)
			return
		}
		items = append(items, a)
	}
	if err = rows.Err(); err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, map[string]any{"items": items, "page": page, "page_size": size})
}
func validateReps(reps []Rep, last float64) bool {
	if len(reps) > 500 {
		return false
	}
	end := 0.0
	for _, rep := range reps {
		if rep.Start < end || rep.Start >= rep.Turn || rep.Turn >= rep.End || rep.End > last+0.001 {
			return false
		}
		end = rep.End
	}
	return true
}
func (s *Service) change(w http.ResponseWriter, r *http.Request, owner int64, action string) {
	var input changes
	if action != "cancel" {
		if err := parseBody(w, r, &input); err != nil {
			fail(w, err)
			return
		}
	}
	ctx := r.Context()
	tx, err := s.db.Begin(ctx)
	if err != nil {
		fail(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()
	a, err := s.locked(ctx, tx, owner, chi.URLParam(r, "id"))
	if err != nil {
		fail(w, err)
		return
	}
	switch action {
	case "link":
		if len(input.Set) == 0 {
			fail(w, errInput)
			return
		}
		var set *int64
		if err = json.Unmarshal(input.Set, &set); err != nil || set != nil && *set < 1 {
			fail(w, errInput)
			return
		}
		err = checkLink(ctx, tx, owner, set, nil)
		a.Set = set
	case "cancel":
		if a.Status != "cancelled" {
			tag, e := tx.Exec(ctx, "DELETE FROM motion_jobs WHERE analysis_id=$1", a.ID)
			err = e
			if err == nil && tag.RowsAffected() == 0 {
				err = errConflict
			}
			for name, st := range a.Stages {
				if st.Status == "running" || st.Status == "pending" {
					st.Status = "cancelled"
					a.Stages[name] = st
				}
			}
			a.Status = "cancelled"
		}
	default:
		start := input.Stage
		if action == "segmentation" {
			start, err = input.edit(&a)
			if err != nil {
				fail(w, err)
				return
			}
		} else if input.Revision != 0 && input.Revision != a.Revision {
			fail(w, errConflict)
			return
		}
		prereq, ok := map[string]string{"normalize": "", "pose": "proxy.mp4", "metrics": "raw.json", "motion": "result.json", "report": "result.json"}[start]
		if !ok {
			fail(w, errInput)
			return
		}
		if prereq != "" && a.paths[prereq] == "" || start == "report" && !a.AI {
			fail(w, errConflict)
			return
		}
		var active bool
		err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM motion_jobs WHERE analysis_id=$1)", a.ID).Scan(&active)
		if err == nil && active {
			if action == "segmentation" {
				_, err = tx.Exec(ctx, "DELETE FROM motion_jobs WHERE analysis_id=$1", a.ID)
			} else {
				err = errConflict
			}
		}
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO motion_revisions(analysis_id,revision,options,stages,files)
 SELECT id,revision,options,stages,files FROM motion_analyses WHERE id=$1`, a.ID)
			if err != nil {
				fail(w, err)
				return
			}
			a.Revision++
			stagesFrom(&a, start)
			a.Status = statusOf(a.Stages)
			err = enqueue(ctx, tx, a.ID, a.Revision, start)
		}
	}
	if err == nil {
		err = save(ctx, tx, a)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		fail(w, err)
		return
	}
	a, err = s.get(ctx, owner, a.ID)
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, a)
}
