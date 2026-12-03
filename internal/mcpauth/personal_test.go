package mcpauth

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWebClientCanRegisterItsConfiguredHTTPSCallback(t *testing.T) {
	s, _ := testServer(t)
	callback := "https://claude.ai/api/mcp/auth_callback"
	s.cfg.HostedRedirectURIs = []string{callback}
	id := registerNative(t, s, callback)
	client, ok := s.resolveClient(id)
	if !ok || !client.public || !client.allowsRedirect(callback) || client.allowsRedirect(callback+"/other") {
		t.Fatal("registered public client must accept only its exact HTTPS callback")
	}
	cookie, csrf := beginConsent(t, s, nativeQuery(s, id, callback))
	if w := approve(t, s, nativeQuery(s, id, callback), cookie, csrf, "invalid-code"); w.Code != http.StatusUnauthorized {
		t.Fatalf("invalid profile code returned %d, want 401", w.Code)
	}
}

func TestProfileConsentIsReadOnlyEvenForConfiguredOwner(t *testing.T) {
	s, _ := testServer(t)
	query := authorizeQuery(s)
	login, err := s.IssueLoginCode(t.Context(), s.cfg.OwnerID)
	require.NoError(t, err)
	cookie, csrf := beginConsent(t, s, query)
	approval := approve(t, s, query, cookie, csrf, login)
	require.Equal(t, http.StatusSeeOther, approval.Code)
	redirect, err := url.Parse(approval.Header().Get("Location"))
	require.NoError(t, err)
	result := tokens(t, tokenRequest(s, codeForm(s, redirect.Query().Get("code"))))
	require.Equal(t, ReadScope+" offline_access", result["scope"])
	r := httptest.NewRequest("GET", s.resource(), nil)
	r.Header.Set("Authorization", "Bearer "+result["access_token"].(string))
	w := httptest.NewRecorder()
	s.Protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := OwnerID(r.Context())
		require.True(t, ok)
		require.Equal(t, s.cfg.OwnerID, id)
		require.False(t, CanWrite(r.Context()))
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(w, r)
	require.Equal(t, http.StatusNoContent, w.Code)
}

func (s *memoryStore) SetLoginCode(_ context.Context, id int64, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.profiles == nil {
		s.profiles = make(map[string]int64)
	}
	maps.DeleteFunc(s.profiles, func(_ string, owner int64) bool { return owner == id })
	s.profiles[key] = id
	return nil
}
func (s *memoryStore) DeletePersonal(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.profiles, func(_ string, owner int64) bool { return owner == id })
	s.grants = slices.DeleteFunc(s.grants, func(g memoryGrant) bool { return g.owner == id })
	return nil
}
