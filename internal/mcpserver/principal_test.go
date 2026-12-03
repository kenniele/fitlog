package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"fitlog/internal/controlcenter"
)

type journalRecord struct {
	owner int64
	data  json.RawMessage
}

type separateJournals struct {
	controlcenter.Store
	records []journalRecord
}

func (s *separateJournals) Settings(_ context.Context, owner int64, _ string) (controlcenter.Settings, error) {
	zone := "UTC"
	if owner == 42 {
		zone = "Europe/Moscow"
	}
	return controlcenter.Settings{Timezone: zone}, nil
}

func (s *separateJournals) Overview(context.Context, int64, controlcenter.DateRange, *time.Location) (controlcenter.Overview, error) {
	return controlcenter.Overview{}, nil
}

func (s *separateJournals) Create(_ context.Context, owner int64, _ string, raw json.RawMessage, _ *time.Location) (json.RawMessage, error) {
	s.records = append(s.records, journalRecord{owner: owner, data: raw})
	return json.Marshal(map[string]int{"id": len(s.records)})
}

func (s *separateJournals) Get(_ context.Context, owner int64, _ string, id int64, _ *time.Location) (json.RawMessage, error) {
	if id <= 0 || id > int64(len(s.records)) || s.records[id-1].owner != owner {
		return nil, controlcenter.ErrNotFound
	}
	return s.records[id-1].data, nil
}

func httpTool(t *testing.T, handler http.Handler, credential, tool string, args any) *httptest.ResponseRecorder {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
	require.NoError(t, err)
	request := httptest.NewRequest(http.MethodPost, "http://localhost/mcp", bytes.NewReader(payload))
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("MCP-Protocol-Version", "2025-11-25")
	if credential != "" {
		request.Header.Set("Authorization", "Bearer "+credential)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, request)
	return rec
}

// These are the fields exercised by the owner-isolation scenarios.
type journalToolReply struct {
	IsError bool
	Output  struct {
		Timezone string
		Data     struct {
			ID       int
			Program  string                         `json:"program_name"`
			Estimate *controlcenter.BodyFatEstimate `json:"body_fat_estimate"`
		}
	} `json:"structuredContent"`
}

func journalReply(t *testing.T, rec *httptest.ResponseRecorder) journalToolReply {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code)
	var envelope struct{ Result *journalToolReply }
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
	require.NotNil(t, envelope.Result, rec.Body.String())
	return *envelope.Result
}

func TestHTTPRequiresAuthenticatedJournal(t *testing.T) {
	handler := NewHandler(&testStore{}, Options{OwnerID: 42})
	rec := httpTool(t, handler, "", "get_context", map[string]any{})
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestStreamableHTTPAlternatingJournalOwners(t *testing.T) {
	type authKey struct{}
	type grant struct {
		owner int64
		write bool
	}
	grants := map[string]grant{"alice": {42, true}, "bob": {84, true}, "bob-reader": {84, false}}
	opts := Options{OwnerID: 42, EstimatedTDEE: 2400,
		ResolveOwner: func(ctx context.Context) (int64, bool) {
			g, ok := ctx.Value(authKey{}).(grant)
			return g.owner, ok
		},
		CanWrite: func(ctx context.Context) bool {
			g, _ := ctx.Value(authKey{}).(grant)
			return g.write
		},
	}
	store := &separateJournals{}
	mcpHandler := NewHandler(store, opts)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g, ok := grants[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]; ok {
			r = r.WithContext(context.WithValue(r.Context(), authKey{}, g))
		}
		mcpHandler.ServeHTTP(w, r)
	})

	require.Equal(t, http.StatusUnauthorized, httpTool(t, handler, "unknown", "get_context", map[string]any{}).Code)
	for i, who := range []string{"alice", "bob"} {
		args := map[string]any{"request_id": "same-request-id", "started_at": "2026-11-20T12:00:00Z", "program_name": who,
			"exercises": []any{map[string]any{"name": "Squat", "sets": []any{map[string]any{"type": "working", "weight_kg": nil, "reps": 5}}}}}
		rec := httpTool(t, handler, who, "log_workout", args)
		write := journalReply(t, rec)
		require.Equal(t, i+1, write.Output.Data.ID, rec.Body.String())
	}
	for _, tc := range []struct {
		who            string
		id             int
		wantName, zone string
	}{
		{"alice", 1, "alice", "Europe/Moscow"}, {"bob", 1, "", ""}, {"bob-reader", 2, "bob", "UTC"}, {"alice", 2, "", ""},
	} {
		rec := httpTool(t, handler, tc.who, "get_workout", map[string]int{"id": tc.id})
		read := journalReply(t, rec)
		require.Equal(t, tc.wantName == "", read.IsError, rec.Body.String())
		require.Equal(t, tc.wantName, read.Output.Data.Program)
		require.Equal(t, tc.zone, read.Output.Timezone)
	}
	for _, tc := range []struct {
		who  string
		tdee float64
	}{{"alice", 2400}, {"bob", 0}} {
		rec := httpTool(t, handler, tc.who, "get_analytics", map[string]string{"kind": "body"})
		analytics := journalReply(t, rec)
		require.NotNil(t, analytics.Output.Data.Estimate, rec.Body.String())
		require.Equal(t, tc.tdee, analytics.Output.Data.Estimate.TDEEKcal)
	}
	rec := httpTool(t, handler, "bob-reader", "log_workout", map[string]any{})
	require.Contains(t, rec.Body.String(), `"error"`)
	require.Len(t, store.records, 2)
}
