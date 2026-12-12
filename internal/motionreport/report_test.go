package motionreport

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"fitlog/internal/chatgpt"
)

type testPlan func(context.Context, string, string, any, json.RawMessage) (chatgpt.Response, error)

func (testPlan) Model(context.Context) (string, error) { return "test-model", nil }
func (p testPlan) Respond(ctx context.Context, model, instructions string, content any, format json.RawMessage) (chatgpt.Response, error) {
	return p(ctx, model, instructions, content, format)
}

func TestMetricsOnlyAndCache(t *testing.T) {
	dir := t.TempDir()
	data := `{"duration_s":3,"summary":{"needs_review":true,"coverage":0.7},"width":200,"height":200,"frames":[{"t":0,"quality":"medium","landmarks":{"private":[1,2]}}],"repetitions":[{"index":1,"start_s":0,"turn_s":1,"end_s":3,"pull_s":1,"return_s":2,"duration_s":3}],"limitations":[]}`
	if err := os.WriteFile(filepath.Join(dir, "result.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	generator := Generator{OwnerID: 123, Plan: testPlan(func(_ context.Context, model, instructions string, content any, format json.RawMessage) (chatgpt.Response, error) {
		calls++
		encoded, err := json.Marshal(content)
		if err != nil {
			t.Fatal(err)
		}
		for _, forbidden := range []string{"private", "input_image", "workout_set_id"} {
			if strings.Contains(string(encoded), forbidden) {
				t.Errorf("sent %s", forbidden)
			}
		}
		var cfg struct {
			Format struct {
				Type   string
				Strict bool
				Schema json.RawMessage
			}
		}
		if err := json.Unmarshal(format, &cfg); err != nil || !cfg.Format.Strict || cfg.Format.Type != "json_schema" || len(cfg.Format.Schema) == 0 || model != "test-model" {
			t.Fatal("expected account model and strict response schema")
		}
		output := `{"summary":"В подходе различимы обе фазы.","observations":[{"kind":"neutral","text":"Возврат длиннее тяги.","metric_ids":["rep.1.return_s","rep.1.pull_s"],"frame_ids":[],"start_s":0,"end_s":3,"confidence":"medium"}],"limitations":[],"recommendations":[],"insufficient_evidence":false}`
		return chatgpt.Response{Text: output, Model: "test-model"}, nil
	})}
	opts := json.RawMessage(`{"ai_enabled":true,"allow_ai_frames":false,"workout_set_id":123}`)
	if err := generator.Generate(t.Context(), 999, dir, opts); !errors.Is(err, chatgpt.ErrReconnect) {
		t.Fatal("foreign report used owner grant")
	}
	if err := generator.Generate(t.Context(), 123, dir, json.RawMessage(`{"ai_enabled":false}`)); err == nil {
		t.Fatal("report generated without consent")
	}
	for i := 0; i < 2; i++ {
		if err := generator.Generate(t.Context(), 123, dir, opts); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Errorf("requests = %d", calls)
	}
}

func TestRejectUnsupportedObservations(t *testing.T) {
	e := evidence{Metrics: map[string]metric{"set.rep_count": {1, "count", "segmentation"}}, FrameTimes: map[string]float64{}}
	valid := `{"summary":"Видна фаза возврата.","observations":[{"kind":"neutral","text":"Возврат виден.","metric_ids":["set.rep_count"],"frame_ids":[],"start_s":0,"end_s":2,"confidence":"medium"}],"limitations":[],"recommendations":[],"insufficient_evidence":false}`
	for _, raw := range []string{strings.Replace(valid, "set.rep_count", "made.up.metric", 1), strings.Replace(valid, `"end_s":2`, `"end_s":12`, 1), strings.Replace(valid, `"start_s":0,`, "", 1), strings.Replace(valid, "Возврат виден.", "Скорость 5 м/с.", 1), strings.Replace(valid, `"frame_ids":[]`, `"frame_ids":["frame.1"]`, 1)} {
		if _, err := validated(raw, e, 3); err == nil {
			t.Error("accepted unsupported observation")
		}
	}
}

func TestConsentedFramesStayWithEvidence(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires ffmpeg")
	}
	dir := t.TempDir()
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=c=gray:s=64x64:r=10:d=0.5", "-c:v", "libx264", filepath.Join(dir, "proxy.mp4"))
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	r := result{Width: 64, Height: 64, Duration: .5, Repetitions: []rep{{Index: 1, Start: 0, Turn: .2, End: .4}}}
	for _, sec := range []float64{0, .2, .4} {
		r.Frames = append(r.Frames, frame{T: sec, Quality: "medium", Points: map[string][]float64{"hip_L": {24, 44}, "elbow_L": {18, 30}, "wrist_L": {16, 8}}})
	}
	e := makeEvidence(r, options{})
	parts, err := keyframes(t.Context(), dir, r, &e)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.FrameTimes) != 3 || len(parts) != 6 {
		t.Fatalf("expected three labeled crops, got %d blocks", len(parts))
	}
	for i := 1; i < len(parts); i += 2 {
		if !strings.HasPrefix(parts[i]["image_url"], "data:image/jpeg;base64,") {
			t.Error("expected a JPEG crop")
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Error("unexpected persistent frame file")
	}
}
