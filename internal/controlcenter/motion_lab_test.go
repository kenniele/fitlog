package controlcenter

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fitlog/internal/motionlab"
)

func TestMotionLabUsesDashboardSessionForReferenceAndMutations(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "reference"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "reference", "result.json"), []byte(`{"private":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	svc, err := motionlab.New(nil, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(&handlerStore{}, 7, "test", time.UTC, WithMotionLab(svc))
	path := "/motion-lab/reference/files/result.json"
	if res := serve(handler, http.MethodGet, path, "", nil, ""); res.Code != 401 {
		t.Fatalf("unauthorized reference: %d", res.Code)
	}
	cookie := login(t, handler, "test")
	if res := serve(handler, http.MethodGet, path, "", cookie, ""); res.Code != 200 || res.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("protected file: %d %v", res.Code, res.Header())
	}
	if res := serve(handler, http.MethodPost, "/motion-lab/analyses", "", cookie, ""); res.Code != 403 {
		t.Fatalf("no request header: %d", res.Code)
	}
}
