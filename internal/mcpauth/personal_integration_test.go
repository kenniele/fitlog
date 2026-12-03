//go:build integration

package mcpauth

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	"fitlog/internal/controlcenter"
	"fitlog/internal/mcpserver"
)

func TestPersonalMCPPostgresJournalIsolation(t *testing.T) {
	s, pool := integrationServer(t)
	ctx := t.Context()
	repo := controlcenter.NewRepository(pool)
	const first int64 = 914013111
	const second int64 = first + 1
	for _, id := range []int64{first, second} {
		require.NoError(t, repo.DeleteAll(ctx, id))
		defer func() { require.NoError(t, repo.DeleteAll(ctx, id)) }()
	}
	session := func(id int64, name string) int64 {
		t.Helper()
		var result int64
		err := pool.QueryRow(ctx, `INSERT INTO training_sessions(owner_id,program_name,started_at,status)
			VALUES ($1,$2,now(),'active') RETURNING id`, id, name).Scan(&result)
		require.NoError(t, err)
		return result
	}
	a := session(first, "First workout")
	b := session(second, "Second workout")
	query := authorizeQuery(s)
	consent := func(login string) *httptest.ResponseRecorder {
		t.Helper()
		cookie, csrf := beginConsent(t, s, query)
		return approve(t, s, query, cookie, csrf, login)
	}
	code := func(id int64) string {
		t.Helper()
		login, err := s.IssueLoginCode(ctx, id)
		require.NoError(t, err)
		return login
	}
	secret := code(first)
	_, err := pool.Exec(ctx, `UPDATE mcp_personal_connections SET login_expires_at=now()-interval '1 second' WHERE owner_id=$1`, first)
	require.NoError(t, err)
	require.Equal(t, 401, consent(secret).Code)
	secret = code(first)
	_ = code(first)
	require.Equal(t, 401, consent(secret).Code)
	authorize := func(id int64) string {
		t.Helper()
		login := code(id)
		w := consent(login)
		require.Equal(t, 303, w.Code)
		redirect, err := url.Parse(w.Header().Get("Location"))
		require.NoError(t, err)
		require.Equal(t, 401, consent(login).Code)
		return redirect.Query().Get("code")
	}
	firstTokens := tokens(t, tokenRequest(s, codeForm(s, authorize(first))))
	secondTokens := tokens(t, tokenRequest(s, codeForm(s, authorize(second))))
	require.Equal(t, ReadScope+" offline_access", firstTokens["scope"])
	// An owner-only binary during rollback must not recognize personal grants.
	var oldRecognizes bool
	require.NoError(t, pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM mcp_oauth_grants WHERE access_hash=$1 AND binding=$2)`,
		digest(firstTokens["access_token"].(string)), s.binding).Scan(&oldRecognizes))
	require.False(t, oldRecognizes)
	handler := s.Protect(mcpserver.NewHandler(repo, mcpserver.Options{ResolveOwner: OwnerID, OwnerID: s.cfg.OwnerID, CanWrite: CanWrite}))
	rpc := func(token, method string, params any) (int, string) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		require.NoError(t, err)
		r := httptest.NewRequest(http.MethodPost, s.resource(), bytes.NewReader(body))
		r.Header.Set("Accept", "application/json, text/event-stream")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("MCP-Protocol-Version", "2025-11-25")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	firstKey := firstTokens["access_token"].(string)
	secondKey := secondTokens["access_token"].(string)
	status, body := rpc(firstKey, "tools/list", map[string]any{})
	require.Equal(t, 200, status)
	require.Contains(t, body, "list_recovery")
	require.NotContains(t, body, "log_nutrition")
	workout := func(key string, id int64) string {
		t.Helper()
		status, body := rpc(key, "tools/call", map[string]any{"name": "get_workout", "arguments": map[string]any{"id": id}})
		require.Equal(t, 200, status)
		return body
	}
	require.Contains(t, workout(firstKey, a), "First workout")
	require.Contains(t, workout(secondKey, b), "Second workout")
	require.Contains(t, workout(firstKey, b), "record not found")
	require.Contains(t, workout(secondKey, a), "record not found")
	rotate := func(refresh string) *httptest.ResponseRecorder {
		return tokenRequest(s, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "resource": {s.resource()}})
	}
	rotated := tokens(t, rotate(firstTokens["refresh_token"].(string)))
	require.Contains(t, workout(rotated["access_token"].(string), a), "First workout")
	pending := authorize(first)
	unused := code(first)
	require.NoError(t, s.RevokePersonal(ctx, first))
	require.Equal(t, 401, consent(unused).Code)
	require.Equal(t, 400, tokenRequest(s, codeForm(s, pending)).Code)
	require.Equal(t, 400, rotate(rotated["refresh_token"].(string)).Code)
	status, _ = rpc(rotated["access_token"].(string), "tools/list", map[string]any{})
	require.Equal(t, 401, status)
	require.Contains(t, workout(secondKey, b), "Second workout")
	require.NotContains(t, workout(secondKey, a), "First workout")
}
