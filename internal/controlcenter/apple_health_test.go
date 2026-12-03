package controlcenter

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"fitlog/internal/applehealth"
)

func TestAppleHealthSyncRequiresDeviceKey(t *testing.T) {
	handler := NewHandler(nil, 42, "owner-password", time.UTC)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/apple-health/sync", nil)
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("POST /apple-health/sync without a device key returned %d, want 401", response.Code)
	}
}

func TestAppleHealthPrivatePairingAndSync(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, url)
	require.NoError(t, err)
	defer pool.Close()
	const owner int64 = 91045101
	const guest int64 = owner + 1
	repo := NewRepository(pool)
	for _, id := range []int64{owner, guest} {
		require.NoError(t, repo.DeleteAll(ctx, id))
		defer func() { require.NoError(t, repo.DeleteAll(ctx, id)) }()
	}
	health := applehealth.NewStore(pool)
	handler := NewHandler(repo, owner, "", time.UTC, WithAppleHealth(health)) // the guest needs no owner dashboard
	call := func(method, path, key, body string, want int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, "/apple-health/"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+key)
		handler.ServeHTTP(w, r)
		require.Equal(t, want, w.Code, "%s %s => %s", method, path, w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		return w.Body.Bytes()
	}
	link := func(id int64) string {
		t.Helper()
		path, err := health.IssueLink(ctx, id)
		require.NoError(t, err)
		require.True(t, strings.HasPrefix(path, "/apple-health#"))
		return strings.TrimPrefix(path, "/apple-health#")
	}
	connect := func(setup string) string {
		t.Helper()
		var res struct{ Data struct{ Token string } }
		require.NoError(t, json.Unmarshal(call("POST", "connect", setup, "", 200), &res))
		require.NotEmpty(t, res.Data.Token)
		return res.Data.Token
	}
	hr := `{"date":"2026-11-29","metric":"resting_heart_rate_bpm","value":56}`
	resp := `{"date":"2026-11-29","metric":"respiratory_rate","value":14.5}`
	expired := link(guest)
	_, err = pool.Exec(ctx, `UPDATE apple_health_connections SET setup_expires_at=now()-interval '1 second' WHERE owner_id=$1`, guest)
	require.NoError(t, err)
	call("POST", "connect", expired, "", 401)
	oldSetup := link(guest)
	setup := link(guest)
	call("GET", "status", oldSetup, "", 401)
	call("POST", "sync", setup, hr, 401)
	require.Contains(t, string(call("GET", "status", setup, "", 200)), `"enabled":false`)
	key := connect(setup)
	call("POST", "connect", setup, "", 401)
	call("GET", "status", key, "", 401)
	call("DELETE", "connection", key, "", 401)
	call("POST", "sync", key, `{"date":"2026-11-29","metric":"respiratory_rate","value":14,"owner_id":42}`, 400)
	call("POST", "sync", key, `{"date":"2026-02-31","metric":"respiratory_rate","value":14}`, 422)
	call("POST", "sync", key, `{"date":"2026-11-29","metric":"respiratory_rate","value":0}`, 422)
	profile, err := health.Profile(ctx, guest)
	require.NoError(t, err)
	require.Nil(t, profile.LastSyncedAt)
	for _, sample := range []string{hr, resp, hr} {
		call("POST", "sync", key, sample, 200)
	}
	ownerAPI := NewHandler(repo, owner, "test-login", time.UTC, WithAppleHealth(health))
	login := httptest.NewRecorder()
	ownerAPI.ServeHTTP(login, httptest.NewRequest("POST", "/auth/session", strings.NewReader(`{"token":"test-login"}`)))
	require.Equal(t, http.StatusOK, login.Code)
	issue := httptest.NewRequest("POST", "/settings/apple-health/link", nil)
	issue.AddCookie(login.Result().Cookies()[0])
	issue.Header.Set("X-Fitlog-Request", "1")
	issued := httptest.NewRecorder()
	ownerAPI.ServeHTTP(issued, issue)
	require.Equal(t, http.StatusOK, issued.Code)
	var ownerLink struct{ Data struct{ Path string } }
	require.NoError(t, json.Unmarshal(issued.Body.Bytes(), &ownerLink))
	ownerKey := connect(strings.TrimPrefix(ownerLink.Data.Path, "/apple-health#"))
	call("POST", "sync", ownerKey, strings.Replace(hr, "56", "70", 1), 200)
	profile, err = health.Profile(ctx, guest)
	require.NoError(t, err)
	require.NotNil(t, profile.LastSyncedAt)
	require.ElementsMatch(t, []applehealth.Reading{
		{Date: "2026-11-29", Metric: applehealth.RestingHeartRate, Value: 56},
		{Date: "2026-11-29", Metric: applehealth.RespiratoryRate, Value: 14.5},
	}, profile.Readings)
	var count int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM recovery_entries WHERE owner_id=$1`, guest).Scan(&count))
	require.Equal(t, 1, count)
	_, err = pool.Exec(ctx, `INSERT INTO recovery_entries(owner_id,source,entry_date,recovery_score)
		VALUES ($1,'whoop','2026-11-29',87)`, guest)
	require.NoError(t, err)
	date, _ := time.Parse(time.DateOnly, "2026-11-29")
	points, err := repo.loadDaily(ctx, guest, DateRange{From: date, To: date}, time.UTC)
	require.NoError(t, err)
	require.Len(t, points, 1)
	require.Equal(t, 87., *points[0].RecoveryScore)
	require.Equal(t, 56., *points[0].RestingHeartRateBPM)
	// Older imports with an Apple Health source and their own ID remain visible.
	_, err = pool.Exec(ctx, `INSERT INTO recovery_entries(owner_id,source,external_id,entry_date,resting_heart_rate_bpm)
		VALUES ($1,'apple_health','older-file-row','2026-11-30',58)`, guest)
	require.NoError(t, err)
	next := date.AddDate(0, 0, 1)
	points, err = repo.loadDaily(ctx, guest, DateRange{From: next, To: next}, time.UTC)
	require.NoError(t, err)
	require.Equal(t, 58., *points[0].RestingHeartRateBPM)
	key2 := connect(link(guest))
	call("POST", "sync", key, hr, 401)
	call("POST", "sync", key2, hr, 200)
	call("DELETE", "connection", link(guest), "", 204)
	call("POST", "sync", key2, hr, 401)
	profile, err = health.Profile(ctx, guest)
	require.NoError(t, err)
	require.False(t, profile.Enabled)
	require.Len(t, profile.Readings, 2)
	call("POST", "sync", ownerKey, hr, 200)
	require.NoError(t, repo.DeleteAll(ctx, owner))
	call("POST", "sync", ownerKey, hr, 401)
}
