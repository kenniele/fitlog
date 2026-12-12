package motionlab

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The only inputs from Kinetic are the video and the static rig. No reference
// motion, timing or repetitions are available in the worker's private directory.
func TestPrivatePulldownEndToEnd(t *testing.T) {
	fixture := os.Getenv("MOTION_LAB_E2E_FIXTURE")
	if fixture == "" {
		t.Skip("requires a private Kinetic fixture and the installed CPU model")
	}
	fixture, err := filepath.Abs(fixture)
	require.NoError(t, err)
	svc := newTestService(t)
	t.Chdir("../..")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	assets := filepath.Join(svc.root, "assets")
	require.NoError(t, os.Mkdir(assets, 0700))
	rig, err := os.ReadFile(filepath.Join(fixture, "assets", "rig-manifest.json"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(assets, "rig-manifest.json"), rig, 0600))
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, value := range map[string]string{"exercise_id": "lat_pulldown_wide", "athlete_x": ".673", "athlete_y": ".619", "camera_view": "oblique", "declared_reps": "10"} {
		require.NoError(t, writer.WriteField(key, value))
	}
	part, err := writer.CreateFormFile("video", "set.mp4")
	require.NoError(t, err)
	video, err := os.Open(filepath.Join(fixture, "reference", "proxy.mp4"))
	require.NoError(t, err)
	_, err = io.Copy(part, video)
	require.NoError(t, err)
	require.NoError(t, video.Close())
	require.NoError(t, writer.Close())
	handler := svc.Handler(91212207)
	got := request(handler, "POST", "/analyses", writer.FormDataContentType(), body.Bytes())
	require.Equal(t, 202, got.Code)
	var created struct{ Data Analysis }
	require.NoError(t, json.Unmarshal(got.Body.Bytes(), &created))
	path := "/analyses/" + created.Data.ID
	t.Cleanup(func() { request(handler, "DELETE", path, "", nil) })
	worker := &workerProcess{}
	defer worker.stop()
	task, err := svc.claim(ctx, "cv")
	require.NoError(t, err)
	require.Equal(t, created.Data.ID, task.ID)
	svc.process(ctx, task, worker)
	a, err := svc.get(ctx, 91212207, task.ID)
	require.NoError(t, err)
	require.Equal(t, "succeeded", a.Stages["metrics"].Status, a.Error)
	require.Equal(t, "succeeded", a.Stages["motion"].Status, a.Error)
	require.Equal(t, "skipped", a.Stages["report"].Status)
	require.NotNil(t, a.RepCount)
	require.Positive(t, *a.RepCount)
	var motion struct {
		Format string
		Joints int `json:"joint_count"`
		Times  []float64
		Valid  []bool
	}
	file := func(name string) []byte {
		rr := request(handler, "GET", path+"/files/"+name, "", nil)
		require.Equal(t, 200, rr.Code)
		return rr.Body.Bytes()
	}
	require.NoError(t, json.Unmarshal(file("motion.json"), &motion))
	require.Equal(t, "local-trs-f32le", motion.Format)
	require.Len(t, motion.Valid, len(motion.Times))
	require.Contains(t, motion.Valid, true)
	require.Len(t, file("rig.bin"), len(motion.Times)*motion.Joints*10*4)
	require.True(t, bytes.HasPrefix(file("preview.jpg"), []byte{0xff, 0xd8}))
}
