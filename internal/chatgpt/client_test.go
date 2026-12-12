package chatgpt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAdviseRenewsOnceAndUsesCatalog(t *testing.T) {
	var refreshes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			refreshes.Add(1)
			require.NoError(t, r.ParseForm())
			require.Equal(t, "issued-client", r.Form.Get("client_id"))
			require.Equal(t, "old-refresh", r.Form.Get("refresh_token"))
			require.Equal(t, "refresh_token", r.Form.Get("grant_type"))
			require.Equal(t, "https://api.openai.com/v1", r.Form.Get("resource"))
			fmt.Fprint(w, `{"access_token":"new-access","refresh_token":"new-refresh","token_type":"Bearer","expires_in":3600}`)
		case "/models":
			require.Equal(t, "Bearer new-access", r.Header.Get("Authorization"))
			fmt.Fprint(w, `{"models":[{"slug":"hidden","visibility":"hide"},{"slug":"available","visibility":"list"}]}`)
		case "/responses":
			var payload map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
			require.Equal(t, "available", payload["model"])
			require.Equal(t, false, payload["store"])
			require.Equal(t, true, payload["stream"])
			require.Equal(t, "instructions", payload["instructions"])
			require.Equal(t, "Bearer new-access", r.Header.Get("Authorization"))
			fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"advice\"}\n\ndata: {\"type\":\"response.completed\"}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "credentials.json")
	b, err := json.Marshal(credentials{TelegramOwner: 123, ClientID: "issued-client", Subject: "owner", AccessToken: "old-access", RefreshToken: "old-refresh", Scope: []string{"chatgpt.tokens.use.direct", "resource.invoke", "offline_access"}, ExpiresAt: time.Now().Add(-time.Hour)})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, b, 0600))
	call := func() error {
		c := New(path, "", 123)
		c.api = server.URL
		c.tokenURL = server.URL + "/token"
		result, err := c.Advise(context.Background(), "instructions", []byte(`{"plan":1}`))
		if err == nil && result != "advice" {
			return fmt.Errorf("unexpected result %q", result)
		}
		return err
	}
	done := make(chan error, 2)
	go func() { done <- call() }()
	go func() { done <- call() }()
	require.NoError(t, <-done)
	require.NoError(t, <-done)
	require.EqualValues(t, 1, refreshes.Load())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(data), "new-refresh")
	require.NotContains(t, string(data), "old-refresh")
}

func TestStreamFailsClosed(t *testing.T) {
	partial := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n"
	for _, suffix := range []string{"", "data: [DONE]\n\n", "data: {\"type\":\"response.failed\"}\n\n", "data: {\"type\":\"response.incomplete\"}\n\n", "data: not-json\n\n"} {
		out, err := readResponse(strings.NewReader(partial + suffix))
		require.Error(t, err)
		require.Empty(t, out)
	}
	_, err := readResponse(io.LimitReader(strings.NewReader(""), 0))
	require.Error(t, err)
}

func TestRefreshFailurePreservesOrClearsSession(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		reconnect  bool
	}{
		{"expired", `{"error":"invalid_grant"}`, 400, true},
		{"reused", `{"error":{"code":"refresh_token_reused"}}`, 401, true},
		{"network", `{"error":"offline"}`, 503, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			path := filepath.Join(t.TempDir(), "credentials.json")
			require.NoError(t, saveCredentials(path, credentials{TelegramOwner: 123, ClientID: "app", Subject: "owner", AccessToken: "access", RefreshToken: "rotating", Scope: []string{"resource.invoke", "chatgpt.tokens.use.direct"}}))
			c := New(path, "test", 123)
			c.tokenURL = srv.URL
			for range 2 {
				_, err := c.accessToken(context.Background())
				require.Error(t, err)
				require.Equal(t, tc.reconnect, errors.Is(err, ErrReconnect))
			}
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, !tc.reconnect, strings.Contains(string(raw), "rotating"))
			if tc.reconnect {
				require.EqualValues(t, 1, requests.Load())
			}
		})
	}
}

func TestUsageLimitIsOnlyExactResponseCode(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		limit  bool
	}{
		{429, "subscription_sharing_usage_limit_exceeded", true}, {429, "rate_limit_exceeded", false}, {401, "subscription_sharing_invalid_user", false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			fmt.Fprintf(w, `{"error":{"code":%q}}`, tc.code)
		}))
		c := New("", "", 123)
		c.api = srv.URL
		_, err := c.apiRequest(context.Background(), "GET", "/models", "token", nil)
		srv.Close()
		require.Error(t, err)
		require.Equal(t, tc.limit, errors.Is(err, ErrUsageLimit))
		require.NotErrorIs(t, err, ErrReconnect)
	}
}

func TestOwnerMismatchStopsBeforeHTTP(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.json")
	require.NoError(t, saveCredentials(path, credentials{TelegramOwner: 1, ClientID: "app", Subject: "owner", AccessToken: "access", RefreshToken: "rotating", Scope: []string{"resource.invoke", "chatgpt.tokens.use.direct"}}))
	c := New(path, "test", 2)
	c.http = nil // Any call would spend the original owner's allowance.
	_, err := c.Advise(context.Background(), "test", nil)
	require.ErrorIs(t, err, ErrReconnect)
}

func TestPlanStructuredReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.json")
	require.NoError(t, saveCredentials(path, credentials{TelegramOwner: 123, ClientID: "app", Subject: "owner", AccessToken: "test-access", RefreshToken: "rotating", Scope: []string{"resource.invoke", "chatgpt.tokens.use.direct"}, ExpiresAt: time.Now().Add(time.Hour)}))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer test-access", r.Header.Get("Authorization"))
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, true, body["stream"])
		require.Equal(t, false, body["store"])
		require.NotContains(t, body, "max_output_tokens")
		require.Equal(t, "test-model", body["model"])
		encoded, err := json.Marshal(body)
		require.NoError(t, err)
		require.Contains(t, string(encoded), "input_image")
		require.Contains(t, string(encoded), "json_schema")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"{}\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"model\":\"served-model\",\"usage\":{\"output_tokens\":2}}}\n\n")
	}))
	defer server.Close()
	client := New(path, "test-model", 123)
	client.api = server.URL
	response, err := client.Respond(t.Context(), "test-model", "report", []map[string]string{{"type": "input_image", "image_url": "data:image/jpeg;base64,AA=="}}, json.RawMessage(`{"format":{"type":"json_schema"}}`))
	require.NoError(t, err)
	require.Equal(t, "{}", response.Text)
	require.Equal(t, "served-model", response.Model)
	require.JSONEq(t, `{"output_tokens":2}`, string(response.Usage))
}
