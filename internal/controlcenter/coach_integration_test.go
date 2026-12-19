package controlcenter

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"fitlog/internal/domain"
	"fitlog/internal/fatsecret"
)

const (
	coachLinksPath       = "/settings/coach-links"
	coachOwner     int64 = 9_102_030_401
)

func coachRequest(handler http.Handler, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(requestHeader, "1")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	return response
}

func coachTestRepo(t *testing.T) *PostgresRepository {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, url)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	repo := NewRepository(pool)
	for _, id := range []int64{coachOwner, coachOwner + 1} {
		require.NoError(t, repo.DeleteAll(ctx, id))
		t.Cleanup(func() { require.NoError(t, repo.DeleteAll(context.Background(), id)) })
	}
	return repo
}

func issueCoachLink(t *testing.T, handler http.Handler, input string) (string, int64) {
	t.Helper()
	session := login(t, handler, "secret")
	resp := serve(handler, "POST", coachLinksPath, input, session, "1")
	require.Equal(t, 201, resp.Code, resp.Body.String())
	var issued struct {
		Data struct {
			Link coachLink `json:"link"`
			Path string    `json:"path"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &issued))
	require.Regexp(t, "^/coach#[A-Za-z0-9_-]{43}$", issued.Data.Path)
	return strings.TrimPrefix(issued.Data.Path, "/coach#"), issued.Data.Link.ID
}

func TestCoachLinkLifecycle(t *testing.T) {
	repo := coachTestRepo(t)
	const owner = coachOwner
	ctx := t.Context()
	loc, err := time.LoadLocation("Europe/Moscow")
	require.NoError(t, err)
	handler := NewHandler(repo, owner, "secret", loc)
	session := login(t, handler, "secret")
	input := `{"label":"private label","history_days":7,"expires_days":30,"nutrition":true}`
	require.Equal(t, 401, serve(handler, "POST", coachLinksPath, input, nil, "1").Code)
	require.Equal(t, 403, serve(handler, "POST", coachLinksPath, input, session, "").Code)
	require.Equal(t, 401, serve(handler, "GET", "/coach", "", session, "").Code)
	for _, bad := range []string{
		`{"history_days":7,"expires_days":7}`,
		`{"history_days":31,"expires_days":30,"nutrition":true}`,
		`{"history_days":30,"expires_days":0,"training":true}`,
	} {
		require.Equal(t, 422, serve(handler, "POST", coachLinksPath, bad, session, "1").Code, bad)
	}
	token, id := issueCoachLink(t, handler, input)
	idPath := coachLinksPath + "/" + strconv.FormatInt(id, 10)
	list := serve(handler, "GET", coachLinksPath, "", session, "")
	require.Equal(t, 200, list.Code)
	require.Contains(t, list.Body.String(), "private label")
	require.NotContains(t, list.Body.String(), token)
	day := time.Now().In(loc).AddDate(0, 0, -1).Format(time.DateOnly)
	_, err = repo.pool.Exec(ctx, `INSERT INTO nutrition_days (owner_id,entry_date,calories_kcal,protein_g,notes) VALUES ($1,$2,2345,0,'private notes')`, int64(owner), day)
	require.NoError(t, err)
	report := coachRequest(handler, "GET", "/coach?history_days=30&training=true&owner_id=8", token)
	require.Equal(t, 200, report.Code, report.Body.String())
	require.Equal(t, "no-store", report.Header().Get("Cache-Control"))
	var result struct {
		Data struct {
			Days []map[string]any `json:"days"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(report.Body.Bytes(), &result))
	require.Len(t, result.Data.Days, 7)
	for _, point := range result.Data.Days {
		require.Len(t, point, 2)
		require.Contains(t, point, "nutrition")
	}
	yesterday := result.Data.Days[5]
	require.Equal(t, day, yesterday["date"])
	require.Equal(t, float64(2345), yesterday["nutrition"].(map[string]any)["calories_kcal"])
	require.Equal(t, float64(0), yesterday["nutrition"].(map[string]any)["protein_g"])
	for _, key := range []string{"private", "owner_id", "weight_kg", "training", "recovery", "notes", "external_id", token} {
		require.NotContains(t, report.Body.String(), key)
	}
	for _, test := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/coach/activities", 403}, {"GET", "/coach/meals?date=2001-01-01", 403},
		{"GET", "/dashboard/overview", 401}, {"GET", "/widget", 401}, {"GET", coachLinksPath, 401},
		{"POST", "/nutrition", 401}, {"POST", coachLinksPath, 401}, {"DELETE", idPath, 401}, {"POST", "/coach", 405},
	} {
		got := coachRequest(handler, test.method, test.path, token)
		require.Equal(t, test.want, got.Code, "%s %s", test.method, test.path)
	}
	other := NewHandler(repo, owner+1, "secret", loc)
	require.Equal(t, 401, coachRequest(other, "GET", "/coach", token).Code)
	require.Equal(t, 404, serve(other, "DELETE", idPath, "", login(t, other, "secret"), "1").Code)
	require.Equal(t, 403, serve(handler, "DELETE", idPath, "", session, "").Code)
	second, secondID := issueCoachLink(t, handler, input)
	require.NotEqual(t, token, second)
	require.Equal(t, 204, serve(handler, "DELETE", idPath, "", session, "1").Code)
	require.Equal(t, 401, coachRequest(handler, "GET", "/coach", token).Code)
	require.Equal(t, 200, coachRequest(handler, "GET", "/coach", second).Code)
	for range 6 {
		require.Equal(t, 403, coachRequest(handler, "GET", "/coach/activities", second).Code)
	}
	_, err = repo.pool.Exec(ctx, "UPDATE coach_links SET expires_at=now() WHERE id=$1", secondID)
	require.NoError(t, err)
	require.Equal(t, 401, coachRequest(handler, "GET", "/coach", second).Code)
	require.NotContains(t, serve(handler, "GET", coachLinksPath, "", session, "").Body.String(), "private label")
}

func TestCoachFinishedWorkoutsAndRecovery(t *testing.T) {
	repo := coachTestRepo(t)
	ctx := t.Context()
	loc, err := time.LoadLocation("Europe/Moscow")
	require.NoError(t, err)
	_, err = repo.pool.Exec(ctx, `INSERT INTO dashboard_settings (owner_id,timezone) VALUES ($1,$2)`, coachOwner, loc.String())
	require.NoError(t, err)
	date := time.Now().In(loc).AddDate(0, 0, -1).Format(time.DateOnly)
	start, err := time.ParseInLocation(time.DateOnly, date, loc)
	require.NoError(t, err)
	_, err = repo.pool.Exec(ctx, `WITH s AS (
   INSERT INTO training_sessions(owner_id,program_name,status,started_at,scheduled_at,finished_at,notes)
   VALUES ($1,'Сила','finished',$2,$3,$4,'private session') RETURNING id
  ), e AS (
   INSERT INTO training_session_exercises(session_id,position,name,note)
   SELECT id,1,'Тяга','private exercise' FROM s RETURNING id
  )
  INSERT INTO training_sets(session_exercise_id,position,type,actual_weight_kg,actual_reps,actual_rir,completed_at,notes)
  SELECT id,1,'working',62.5,8,0,$4,'private comment' FROM e
  UNION ALL SELECT id,2,'working',80,8,1,NULL,'private planned' FROM e`,
		coachOwner, start, start.Add(-time.Hour), start.Add(45*time.Minute))
	require.NoError(t, err)
	_, err = repo.pool.Exec(ctx, `INSERT INTO training_sessions(owner_id,program_name,status,started_at) VALUES
  ($1,'private in progress','active',$2),($3,'private owner','finished',$2),($1,'private old','finished',$4)`,
		coachOwner, start, coachOwner+1, start.AddDate(0, 0, -7))
	require.NoError(t, err)
	_, err = repo.pool.Exec(ctx, `INSERT INTO recovery_entries(owner_id,entry_date,recovery_score,daily_strain,notes) VALUES ($1,$2,78,12.5,'private recovery')`, coachOwner, date)
	require.NoError(t, err)
	_, err = repo.pool.Exec(ctx, `INSERT INTO sleep_entries(owner_id,sleep_date,actual_sleep_seconds,is_nap) VALUES ($1,$2,27000,false),($1,$2,1800,true)`, coachOwner, date)
	require.NoError(t, err)
	handler := NewHandler(repo, coachOwner, "secret", time.UTC)
	token, _ := issueCoachLink(t, handler, `{"history_days":7,"expires_days":7,"training":true,"recovery":true}`)
	report := coachRequest(handler, "GET", "/coach", token)
	require.Equal(t, 200, report.Code, report.Body.String())
	for _, key := range []string{"private", "nutrition", "notes", "external_id", "weight_7d", "body_fat"} {
		require.NotContains(t, report.Body.String(), key)
	}
	var result struct {
		Data struct {
			Days     []coachDay `json:"days"`
			Timezone string     `json:"timezone"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(report.Body.Bytes(), &result))
	require.Equal(t, loc.String(), result.Data.Timezone)
	require.Len(t, result.Data.Days, 7)
	yesterday := result.Data.Days[5]
	require.Len(t, yesterday.Training, 1)
	require.JSONEq(t, `{"name":"Сила","duration_seconds":2700,"exercises":[{"name":"Тяга","sets":[{"type":"working","weight_kg":62.5,"reps":8,"rir":0}]}]}`, string(yesterday.Training[0]))
	require.NotNil(t, result.Data.Days[6].Training)
	require.Empty(t, result.Data.Days[6].Training)
	require.Equal(t, int64(27000), *yesterday.Recovery.Sleep)
	require.Equal(t, 78.0, *yesterday.Recovery.Recovery)
	require.Equal(t, 12.5, *yesterday.Recovery.Strain)
	require.Equal(t, 403, coachRequest(handler, "GET", "/coach/meals?date="+date, token).Code)
}

func TestCoachProviderBoundaries(t *testing.T) {
	repo := coachTestRepo(t)
	loc, err := time.LoadLocation("Europe/Moscow")
	require.NoError(t, err)
	now := time.Now().In(loc)
	today := now.Format(time.DateOnly)
	first := now.AddDate(0, 0, -6).Format(time.DateOnly)
	calls := 0
	meals := func(ctx context.Context, day time.Time) ([]domain.MealEntry, error) {
		calls++
		require.Equal(t, loc.String(), day.Location().String())
		switch calls {
		case 2:
			return nil, errors.New("private upstream error")
		case 3:
			return []domain.MealEntry{{DateInt: fatsecret.ToDateInt(day) - 1, FoodName: "private wrong day"}}, nil
		case 4:
			require.NoError(t, repo.DeleteAll(ctx, coachOwner))
		}
		calories := 124.0
		return []domain.MealEntry{{DateInt: fatsecret.ToDateInt(day), Meal: domain.MealLunch, FoodName: "Творог", FoodEntryDescription: "100 г", Calories: &calories, ExternalID: "private id"}}, nil
	}
	activities := func(_ context.Context, window domain.TimeRange) ([]domain.Workout, error) {
		require.Equal(t, first, window.From.Format(time.DateOnly))
		start := window.From.UTC()
		return []domain.Workout{
			{Start: start.Add(-time.Minute), End: start.Add(time.Hour), SportName: "private previous day"},
			{Start: start, End: start.Add(time.Hour), SportName: "Walking", ExternalID: "private id"},
			{Start: window.To, End: window.To.Add(time.Hour), SportName: "private future"},
		}, nil
	}
	handler := NewHandler(repo, coachOwner, "secret", loc, WithCoachSources(meals, activities))
	token, _ := issueCoachLink(t, handler, `{"history_days":7,"expires_days":90,"nutrition":true,"recovery":true}`)
	get := func(date string) *httptest.ResponseRecorder {
		return coachRequest(handler, "GET", "/coach/meals?date="+date, token)
	}
	for _, date := range []string{"", now.AddDate(0, 0, -7).Format(time.DateOnly), now.AddDate(0, 0, 1).Format(time.DateOnly)} {
		require.Equal(t, 403, get(date).Code)
	}
	require.Zero(t, calls)
	require.JSONEq(t, `{"data":{"items":[{"meal":"Lunch","name":"Творог","description":"100 г","units":null,"calories_kcal":124,"protein_g":null,"fat_g":null,"carbohydrates_g":null}]}}`, get(first).Body.String())
	for range 2 {
		failed := get(first)
		require.Equal(t, 503, failed.Code)
		require.NotContains(t, failed.Body.String(), "private")
	}
	require.JSONEq(t, `{"data":{"items":[{"name":"Walking","date":"`+first+`","duration_seconds":3600,"strain":null,"average_hr_bpm":null,"distance_m":null}]}}`, coachRequest(handler, "GET", "/coach/activities", token).Body.String())
	require.Equal(t, 200, coachRequest(handler, "GET", "/coach", token).Code)
	require.Equal(t, 401, get(today).Code, "delete-all during a provider request must invalidate the result")
	require.Equal(t, 401, coachRequest(handler, "GET", "/coach", token).Code)
}
