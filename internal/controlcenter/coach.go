package controlcenter

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/time/rate"

	"fitlog/internal/domain"
)

type coachLink struct {
	ID          int64      `json:"id"`
	Label       string     `json:"label"`
	HistoryDays *int       `json:"history_days,omitempty"`
	AllHistory  bool       `json:"all_history"`
	Nutrition   bool       `json:"nutrition"`
	Training    bool       `json:"training"`
	Recovery    bool       `json:"recovery"`
	ExpiresAt   *time.Time `json:"expires_at"`
}

type coachAPI struct {
	*apiHandler
	store     coachStore
	reports   *rate.Limiter
	foodDiary *rate.Limiter
	whoop     *rate.Limiter
}

func newCoachAPI(h *apiHandler) *coachAPI {
	store, ok := h.service.store.(coachStore)
	if !ok {
		return nil
	}
	// Limits are shared per FitLog owner, with independent provider budgets.
	return &coachAPI{apiHandler: h, store: store,
		reports:   rate.NewLimiter(2, 20),
		foodDiary: rate.NewLimiter(rate.Every(2*time.Second), 35),
		whoop:     rate.NewLimiter(rate.Every(10*time.Second), 5),
	}
}

func validCoachPeriod(days *int, unlimited bool, allowed ...int) bool {
	if unlimited {
		return days == nil
	}
	return days != nil && slices.Contains(allowed, *days)
}

func (c *coachAPI) create(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Label        string `json:"label"`
		HistoryDays  *int   `json:"history_days"`
		AllHistory   bool   `json:"all_history"`
		Nutrition    bool   `json:"nutrition"`
		Training     bool   `json:"training"`
		Recovery     bool   `json:"recovery"`
		ExpiresDays  *int   `json:"expires_days"`
		NeverExpires bool   `json:"never_expires"`
	}
	if err := decodeJSONWithLimit(w, r, &input, 2048); err != nil {
		writeRequestError(w, err)
		return
	}
	input.Label = strings.TrimSpace(input.Label)
	if (!input.Nutrition && !input.Training && !input.Recovery) ||
		!validCoachPeriod(input.HistoryDays, input.AllHistory, 7, 14, 30) ||
		!validCoachPeriod(input.ExpiresDays, input.NeverExpires, 7, 30, 90) ||
		utf8.RuneCountInString(input.Label) > 60 || strings.ContainsRune(input.Label, '\x00') {
		writeAPIError(w, http.StatusUnprocessableEntity, "invalid_link", "Проверьте разделы, срок доступа, период и подпись ссылки.", nil)
		return
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		writeServiceError(w, err)
		return
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	hash := sha256.Sum256([]byte(token))
	link := coachLink{
		Label: input.Label, HistoryDays: input.HistoryDays, AllHistory: input.AllHistory,
		Nutrition: input.Nutrition, Training: input.Training, Recovery: input.Recovery,
	}
	if input.ExpiresDays != nil {
		expires := c.now().UTC().AddDate(0, 0, *input.ExpiresDays)
		link.ExpiresAt = &expires
	}
	link, err := c.store.createCoachLink(r.Context(), c.auth.ownerID, hash[:], link)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	// The URL fragment is only returned here. It never needs to be in an HTTP path.
	writeData(w, http.StatusCreated, map[string]any{"link": link, "path": "/coach#" + token})
}

func (c *coachAPI) list(w http.ResponseWriter, r *http.Request) {
	links, err := c.store.listCoachLinks(r.Context(), c.auth.ownerID)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeData(w, http.StatusOK, map[string]any{"items": links})
}

func (c *coachAPI) revoke(w http.ResponseWriter, r *http.Request) {
	id, err := requestID(r)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if err = c.store.revokeCoachLink(r.Context(), c.auth.ownerID, id); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type coachView struct {
	link   coachLink
	window DateRange // inclusive calendar dates, represented in UTC
	now    time.Time // instant in the owner's timezone
	today  time.Time // owner's calendar date, represented in UTC
}

// Convert a calendar date into a boundary for timestamped records. In some
// zones clocks skip midnight and time.Date normalizes to the preceding day.
func (v coachView) localStart(day time.Time) time.Time {
	y, m, d := day.Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, v.now.Location())
	if start.Format(time.DateOnly) < day.Format(time.DateOnly) {
		_, transition := start.ZoneBounds()
		return transition
	}
	return start
}

func (v coachView) timeRange() domain.TimeRange {
	end := v.now
	if v.window.To.Before(v.today) {
		end = v.localStart(v.window.To.AddDate(0, 0, 1))
	}
	return domain.TimeRange{From: v.localStart(v.window.From), To: end}
}

// Archive links page by calendar month. Every read stays bounded to at most
// 31 days, even if the owner has years of history.
func (v *coachView) setWindow(month []string) error {
	v.window.To = v.today
	if !v.link.AllHistory {
		if len(month) != 0 || v.link.HistoryDays == nil {
			return errCoachScope
		}
		v.window.From = v.today.AddDate(0, 0, 1-*v.link.HistoryDays)
		return nil
	}
	start := v.today.AddDate(0, 0, 1-v.today.Day())
	if len(month) > 0 {
		requested, err := time.Parse("2006-01", month[0])
		if len(month) != 1 || err != nil || requested.Year() < 1 || requested.After(start) {
			return errCoachScope
		}
		if requested.Before(start) {
			v.window.To = requested.AddDate(0, 1, -1)
		}
		start = requested
	}
	v.window.From = start
	return nil
}

type coachRead func(*http.Request, coachView) (any, error)

func denyCoach(w http.ResponseWriter) {
	writeAPIError(w, http.StatusUnauthorized, "invalid_link", "Ссылка недействительна или срок доступа истёк.", nil)
}

var (
	errCoachLimited  = errors.New("coach rate limit")
	errCoachScope    = errors.New("outside coach link")
	errCoachProvider = errors.New("coach data provider unavailable")
)

// All three reads authorize independently. A caller cannot supply an owner,
// scopes, a timezone or a window outside the owner's grant.
func (c *coachAPI) read(fn coachRead) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		header := strings.Fields(r.Header.Get("Authorization"))
		if !c.auth.enabled() || len(header) != 2 || !strings.EqualFold(header[0], "Bearer") || len(header[1]) != 43 {
			denyCoach(w)
			return
		}
		ctx := r.Context()
		hash := sha256.Sum256([]byte(header[1]))
		link, err := c.store.findCoachLink(ctx, c.auth.ownerID, hash[:])
		if errors.Is(err, ErrNotFound) {
			denyCoach(w)
			return
		}
		if err != nil {
			writeServiceError(w, err)
			return
		}
		loc, err := c.userLocation(ctx)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		now := c.now().In(loc)
		// Calendar arithmetic in local time can skip or repeat a date at a
		// timezone transition. Apply the zone only to instant boundaries.
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		view := coachView{link: link, now: now, today: today}
		var result any
		if err = view.setWindow(r.URL.Query()["month"]); err == nil {
			result, err = fn(r, view)
		}
		switch {
		case errors.Is(err, errCoachLimited):
			writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "Слишком много запросов. Повторите чуть позже.", nil)
		case errors.Is(err, errCoachScope):
			writeAPIError(w, http.StatusForbidden, "forbidden", "Эти данные недоступны по ссылке.", nil)
		case errors.Is(err, errCoachProvider):
			writeAPIError(w, http.StatusServiceUnavailable, "provider_unavailable", "Источник данных временно недоступен.", nil)
		case err != nil:
			writeServiceError(w, err)
		default:
			// Upstream calls can take several seconds. Recheck revocation/expiry
			// before releasing data, including after an owner-wide deletion.
			if _, err := c.store.findCoachLink(ctx, c.auth.ownerID, hash[:]); errors.Is(err, ErrNotFound) {
				denyCoach(w)
			} else if err != nil {
				writeServiceError(w, err)
			} else {
				writeData(w, http.StatusOK, result)
			}
		}
	}
}

type coachDay struct {
	Date      string          `json:"date"`
	Nutrition *coachNutrition `json:"nutrition,omitempty"`
	Recovery  *coachRecovery  `json:"recovery,omitempty"`
	// Nil is private. A non-nil empty slice means no completed sessions.
	Training []json.RawMessage `json:"training,omitzero"`
}

type coachNutrition struct {
	Calories        *float64 `json:"calories_kcal"`
	Protein         *float64 `json:"protein_g"`
	Fat             *float64 `json:"fat_g"`
	Carbs           *float64 `json:"carbohydrates_g"`
	Fiber           *float64 `json:"fiber_g"`
	FiberIncomplete bool     `json:"fiber_incomplete"`
}

type coachRecovery struct {
	Sleep       *int64   `json:"sleep_seconds"`
	Performance *float64 `json:"sleep_performance_percent"`
	Deep        *int64   `json:"deep_seconds"`
	REM         *int64   `json:"rem_seconds"`
	Recovery    *float64 `json:"recovery_score"`
	HRV         *float64 `json:"hrv_ms"`
	RestingHR   *float64 `json:"resting_heart_rate_bpm"`
	Strain      *float64 `json:"daily_strain"`
}

func (c *coachAPI) report(r *http.Request, v coachView) (any, error) {
	if !c.reports.Allow() {
		return nil, errCoachLimited
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	loc := v.now.Location()
	points, err := c.store.DailyWindow(ctx, c.auth.ownerID, v.window, loc)
	if err != nil {
		return nil, err
	}
	var workouts map[string][]json.RawMessage
	if v.link.Training {
		workouts, err = c.store.coachWorkouts(ctx, c.auth.ownerID, v.timeRange())
		if err != nil {
			return nil, err
		}
	}
	days := make([]coachDay, 0, len(points))
	for _, p := range points {
		day := coachDay{Date: p.Date}
		if v.link.Nutrition {
			day.Nutrition = &coachNutrition{Calories: p.CaloriesKcal, Protein: p.ProteinG, Fat: p.FatG, Carbs: p.CarbohydratesG, Fiber: p.FiberG, FiberIncomplete: p.FiberIncomplete}
		}
		if v.link.Recovery {
			day.Recovery = &coachRecovery{Sleep: p.SleepSeconds, Performance: p.SleepPerformancePercent, Deep: p.DeepSeconds, REM: p.REMSeconds,
				Recovery: p.RecoveryScore, HRV: p.HRVMs, RestingHR: p.RestingHeartRateBPM, Strain: p.DailyStrain}
		}
		if v.link.Training {
			day.Training = nonNilRaw(workouts[p.Date])
		}
		days = append(days, day)
	}
	return map[string]any{
		"timezone": loc.String(), "today": v.today.Format(time.DateOnly), "days": days,
		"expires_at": v.link.ExpiresAt, "all_history": v.link.AllHistory,
	}, nil
}
