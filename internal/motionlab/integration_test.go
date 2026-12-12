package motionlab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	root := t.TempDir()
	svc, err := New(pool, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func request(router http.Handler, method, path, ctype string, body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	r.Header.Set("Content-Type", ctype)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}
func TestPrivateAnalysisLifecycle(t *testing.T) {
	ctx := context.Background()
	svc := newTestService(t)
	owner := int64(91212201)
	router := svc.Handler(owner)
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	_ = form.WriteField("exercise_id", "lat_pulldown_wide")
	part, _ := form.CreateFormFile("video", "private.mov")
	_, _ = part.Write([]byte("\x00\x00\x00\x18ftypisom000000000000"))
	_ = form.Close()
	res := request(router, "POST", "/analyses", form.FormDataContentType(), b.Bytes())
	if res.Code != 202 {
		t.Fatalf("create %d %s", res.Code, res.Body)
	}
	var body struct {
		Data struct {
			ID       string
			Revision int
			Status   string
		}
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || body.Data.ID == "" || body.Data.Status != "queued" {
		t.Fatalf("create %s", res.Body)
	}
	path := "/analyses/" + body.Data.ID
	defer request(router, "DELETE", path, "", nil)
	res = request(router, "POST", "/analyses", form.FormDataContentType(), b.Bytes())
	if res.Code != 202 || !bytes.Contains(res.Body.Bytes(), []byte(body.Data.ID)) {
		t.Fatalf("non-idempotent create: %s", res.Body)
	}
	for _, suffix := range []string{"", "/files/original"} {
		if got := request(svc.Handler(owner+1), "GET", path+suffix, "", nil).Code; got != 404 {
			t.Fatalf("other owner %s: %d", suffix, got)
		}
	}
	j, err := svc.claim(ctx, "cv")
	if err != nil {
		t.Fatal(err)
	}
	if j.ID != body.Data.ID {
		t.Fatalf("unexpected claim %v", j)
	}
	if res = request(router, "POST", path+"/cancel", "", nil); res.Code != 200 {
		t.Fatal(res.Body)
	}
	if err = svc.applyEvent(ctx, j, event{Stage: "pose", Status: "running"}); err == nil {
		t.Fatal("cancelled worker could publish")
	}
	if res = request(router, "DELETE", path, "", nil); res.Code != 204 {
		t.Fatal(res.Body)
	}
	if _, err = os.Stat(svc.dir(j.ID)); !os.IsNotExist(err) {
		t.Fatalf("private files retained: %v", err)
	}
}

// A protocol fixture exercises the actual persistent child process, SQL leases
// and private filesystem. Its synthetic metrics are not a pose-accuracy test.
const protocolFixture = `#!/usr/bin/env python3
import json, os, sys
from pathlib import Path
def emit(**event):
    print(json.dumps(event), flush=True)
for line in sys.stdin:
    job = json.loads(line)
    out = Path(job["output"])
    stages = {"normalize":["proxy.mp4","timeline.json","preview.jpg"], "pose":["raw.json"], "metrics":["result.json"], "motion":["motion.json","rig.bin"]}
    start = list(stages).index(job["stage"])
    for stage, names in list(stages.items())[start:]:
        emit(stage=stage,status="running",progress=10)
        for name in names:
            content = {"pid":os.getpid(), "repetitions":[], "frames":[{"motion_time_s":0.0},{"motion_time_s":4.0}], "manual":job["options"].get("repetitions")}
            (out/name).write_text(json.dumps(content))
        emit(stage=stage,status="succeeded",files=names)
    emit(done=True,status="completed")
`

func TestWorkerRecoveryManualRevisionAndIndependentReport(t *testing.T) {
	ctx := context.Background()
	svc := newTestService(t)
	owner := int64(91212203)
	if _, err := svc.db.Exec(ctx, "DELETE FROM motion_report_usage WHERE owner_id=$1", owner); err != nil {
		t.Fatal(err)
	}
	router := svc.Handler(owner)
	worker := &workerProcess{}
	t.Cleanup(worker.stop)
	python := filepath.Join(t.TempDir(), "fake-python")
	if err := os.WriteFile(python, []byte(protocolFixture), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOTION_LAB_PYTHON", python)
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	_ = form.WriteField("exercise_id", "lat_pulldown_wide")
	_ = form.WriteField("ai_enabled", "true")
	part, _ := form.CreateFormFile("video", "set.mp4")
	_, _ = part.Write([]byte("\x00\x00\x00\x18ftypisom000000000000"))
	_ = form.Close()
	res := request(router, "POST", "/analyses", form.FormDataContentType(), b.Bytes())
	if res.Code != 202 {
		t.Fatal(res.Body)
	}
	var body struct{ Data Analysis }
	_ = json.Unmarshal(res.Body.Bytes(), &body)
	id := body.Data.ID
	path := "/analyses/" + id
	defer request(router, "DELETE", path, "", nil)
	claim := func(kind string) job {
		t.Helper()
		j, err := svc.claim(ctx, kind)
		if err != nil {
			t.Fatal(err)
		}
		if j.ID != id {
			t.Fatal("unrelated queued job; TEST_DATABASE_URL must be an isolated test database")
		}
		return j
	}
	res = request(router, "GET", "/health", "", nil)
	var health struct{ Data Health }
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &health) != nil || health.Data.Waiting != 1 || health.Data.Oldest == nil || health.Data.Active != 0 {
		t.Fatalf("queued health: %s", res.Body)
	}
	otherHealth, err := svc.health(ctx, owner+100)
	if err != nil || otherHealth.Waiting != 0 || otherHealth.Oldest != nil {
		t.Fatalf("unrelated owner's health: %+v %v", otherHealth, err)
	}
	lost := claim("cv")
	if _, err := svc.db.Exec(ctx, "UPDATE motion_jobs SET lease_until=now()-interval '1 second' WHERE token=$1", lost.Token); err != nil {
		t.Fatal(err)
	}
	actual := claim("cv")
	active, err := svc.health(ctx, owner)
	if err != nil || active.Active != 1 || active.Waiting != 0 {
		t.Fatalf("active health: %+v %v", active, err)
	}
	svc.process(ctx, actual, worker)
	if err := svc.applyEvent(ctx, lost, event{Stage: "pose", Status: "running"}); err == nil {
		t.Fatal("expired lease could publish")
	}
	get := func() Analysis {
		t.Helper()
		a, err := svc.get(ctx, owner, id)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := get()
	if a.Status != "partial" || len(a.Files) != 7 || a.Stages["report"].Status != "pending" {
		t.Fatalf("metrics should be available before report, got %+v", a)
	}
	other := svc.Handler(owner + 1)
	if res = request(other, "GET", path+"/files/proxy.mp4", "", nil); res.Code != 404 {
		t.Fatal("cross-owner artifact read")
	}
	if res = request(other, "DELETE", path, "", nil); res.Code != 404 {
		t.Fatal("cross-owner deletion")
	}
	if res = request(router, "GET", path+"/files/raw.json", "", nil); res.Code != 200 {
		t.Fatal(res.Body)
	}
	temporaryCallCount := 0
	svc.report = func(_ context.Context, reportOwner int64, dir string, opts json.RawMessage) error {
		if reportOwner != owner {
			t.Fatalf("unexpected report owner %d", reportOwner)
		}
		temporaryCallCount++
		if temporaryCallCount < 2 {
			return errors.New("temporary provider failure")
		}
		return os.WriteFile(filepath.Join(dir, "report.json"), []byte(`{"summary":"synthetic"}`), 0600)
	}
	svc.process(ctx, claim("report"), worker)
	if a = get(); a.Stages["metrics"].Status != "succeeded" || a.Stages["report"].Status != "pending" {
		t.Fatalf("report failure lost partial results: %+v", a)
	}
	if _, err := svc.db.Exec(ctx, "UPDATE motion_jobs SET available_at=now() WHERE analysis_id=$1", id); err != nil {
		t.Fatal(err)
	}
	svc.process(ctx, claim("report"), worker)
	a = get()
	if a.Status != "completed" || a.paths["raw.json"] != actual.Token || temporaryCallCount != 2 {
		t.Fatalf("retry failed %+v", a)
	}
	sample, err := svc.health(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	var latencies map[string]struct {
		Samples  int
		P50, P95 float64
	}
	if err = json.Unmarshal(sample.Latency, &latencies); err != nil || latencies["pose"].Samples != 1 || latencies["report"].Samples != 1 || latencies["report"].P95 < latencies["report"].P50 {
		t.Fatalf("stage timings %s %v", sample.Latency, err)
	}
	original := a.paths["result.json"]
	if res = request(router, "PATCH", path+"/segmentation", "application/json", []byte(`{"revision":1,"repetitions":[{"start_s":2,"turn_s":3,"end_s":6}]}`)); res.Code != 422 {
		t.Fatalf("invalid intervals: %d", res.Code)
	}
	if res = request(router, "PATCH", path+"/segmentation", "application/json", []byte(`{"revision":1,"repetitions":[]}`)); res.Code != 200 {
		t.Fatal(res.Body)
	}
	if res = request(router, "PATCH", path+"/segmentation", "application/json", []byte(`{"revision":1,"repetitions":[]}`)); res.Code != 409 {
		t.Fatalf("stale edit: %d", res.Code)
	}
	edited := claim("cv")
	if edited.Start != "metrics" {
		t.Fatalf("edited cv starts with %s", edited.Start)
	}
	svc.process(ctx, edited, worker)
	a = get()
	if a.Revision != 2 || a.paths["result.json"] == original || a.paths["raw.json"] != actual.Token {
		t.Fatalf("bad dependencies %+v", a)
	}
	for _, step := range []struct {
		token      string
		wantManual bool
	}{{original, false}, {a.paths["result.json"], true}} {
		raw, err := os.ReadFile(filepath.Join(svc.dir(id), step.token, "result.json"))
		if err != nil {
			t.Fatal(err)
		}
		var result struct{ Manual *[]Rep }
		_ = json.Unmarshal(raw, &result)
		if (result.Manual != nil) != step.wantManual {
			t.Fatalf("manual revision mismatch %s", raw)
		}
	}
}
func TestRejectMalformedAndOversizedUploadBeforeQueue(t *testing.T) {
	svc, err := New(nil, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	svc.maxBytes = 32
	for _, tc := range []struct {
		data []byte
		want int
	}{{[]byte("this is not a video"), 422}, {bytes.Repeat([]byte{0}, 34), 413}} {
		var b bytes.Buffer
		f := multipart.NewWriter(&b)
		_ = f.WriteField("exercise_id", "lat_pulldown_wide")
		p, _ := f.CreateFormFile("video", "clip.mp4")
		_, _ = p.Write(tc.data)
		_ = f.Close()
		res := request(svc.Handler(1), "POST", "/analyses", f.FormDataContentType(), b.Bytes())
		if res.Code != tc.want {
			t.Fatalf("%d %s", res.Code, res.Body)
		}
		entries, err := os.ReadDir(filepath.Join(svc.root, "analyses"))
		if err != nil || len(entries) != 0 {
			t.Fatal("invalid upload artifacts remained")
		}
	}
}

func TestCropReplacesActiveRevisionAndFencesLateResults(t *testing.T) {
	ctx := context.Background()
	svc := newTestService(t)
	owner := int64(91212204)
	router := svc.Handler(owner)
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	_ = form.WriteField("exercise_id", "lat_pulldown_wide")
	_ = form.WriteField("trim_end_s", "12")
	part, _ := form.CreateFormFile("video", "set.mp4")
	_, _ = part.Write([]byte("\x00\x00\x00\x18ftypisom000000000000"))
	_ = form.Close()
	res := request(router, "POST", "/analyses", form.FormDataContentType(), b.Bytes())
	if res.Code != 202 {
		t.Fatal(res.Body)
	}
	var body struct{ Data Analysis }
	_ = json.Unmarshal(res.Body.Bytes(), &body)
	id := body.Data.ID
	path := "/analyses/" + id
	defer request(router, "DELETE", path, "", nil)
	running, err := svc.claim(ctx, "cv")
	if err != nil {
		t.Fatal(err)
	}
	res = request(router, "PATCH", path+"/segmentation", "application/json", []byte(`{"revision":1,"trim_start_s":8,"athlete_x":0.4,"athlete_y":0.6}`))
	if res.Code != 200 {
		t.Fatal(res.Body)
	}
	a, err := svc.get(ctx, owner, id)
	if err != nil || a.Revision != 2 || *a.TrimStart != 8 || *a.TrimEnd != 12 || *a.AthleteX != 0.4 {
		t.Fatalf("crop %v %v", a, err)
	}
	if err = svc.applyEvent(ctx, running, event{Stage: "normalize", Status: "running"}); err == nil {
		t.Fatal("superseded revision published")
	}
	res = request(router, "PATCH", path+"/segmentation", "application/json", []byte(`{"revision":2,"trim_end_s":null,"athlete_x":null,"athlete_y":null}`))
	if res.Code != 200 {
		t.Fatal(res.Body)
	}
	a, err = svc.get(ctx, owner, id)
	if err != nil || a.TrimEnd != nil || a.AthleteX != nil || *a.TrimStart != 8 {
		t.Fatalf("clear crop bounds %v %v", a, err)
	}
}

func TestLinkedExerciseMatchesPulldownProfile(t *testing.T) {
	for _, name := range []string{"Тяга верхнего блока широким хватом", "Тяга вертикального блока", "Вертикальная тяга", "Lat pull-down", "lat_pulldown_wide"} {
		if !supportedPulldown(name) {
			t.Errorf("rejected %s", name)
		}
	}
	for _, name := range []string{"Тяга верхнего блока за голову", "Тяга верхнего блока одной рукой", "Разгибание рук на верхнем блоке", "Сгибание у верхнего блока", "Lat pulldown close-grip", "Neutral grip lat pull down", "Тяга верхнего блока параллельным хватом"} {
		if supportedPulldown(name) {
			t.Errorf("accepted %s", name)
		}
	}
}
