package controlcenter

import (
	"context"
	"net/http"
	"time"

	"fitlog/internal/domain"
	"fitlog/internal/fatsecret"
)

type coachSources struct {
	meals      func(context.Context, time.Time) ([]domain.MealEntry, error)
	activities func(context.Context, domain.TimeRange) ([]domain.Workout, error)
}

// WithCoachSources binds the single owner's providers. Fetch details on demand
// without persisting the provider diary or exposing provider credentials.
func WithCoachSources(meals func(context.Context, time.Time) ([]domain.MealEntry, error), activities func(context.Context, domain.TimeRange) ([]domain.Workout, error)) ServiceOption {
	return func(s *Service) { s.coach = coachSources{meals: meals, activities: activities} }
}

type coachFood struct {
	Meal        domain.MealKind `json:"meal"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Units       *float64        `json:"units"`
	Calories    *float64        `json:"calories_kcal"`
	Protein     *float64        `json:"protein_g"`
	Fat         *float64        `json:"fat_g"`
	Carbs       *float64        `json:"carbohydrates_g"`
}

func (c *coachAPI) meals(r *http.Request, v coachView) (any, error) {
	day, err := time.Parse(time.DateOnly, r.URL.Query().Get("date"))
	if !v.link.Nutrition || err != nil || day.Year() < 1 || day.After(v.today) ||
		(!v.link.AllHistory && day.Before(v.window.From)) {
		return nil, errCoachScope
	}
	local := v.localStart(day)
	if local.Format(time.DateOnly) != day.Format(time.DateOnly) {
		return nil, errCoachScope
	}
	if c.service.coach.meals == nil {
		return nil, errCoachProvider
	}
	if !c.foodDiary.Allow() {
		return nil, errCoachLimited
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	entries, err := c.service.coach.meals(ctx, local)
	if err != nil {
		return nil, errCoachProvider
	}
	items := make([]coachFood, 0, len(entries))
	for _, e := range entries {
		if e.DateInt != fatsecret.ToDateInt(day) {
			return nil, errCoachProvider
		}
		items = append(items, coachFood{Meal: e.Meal, Name: e.FoodName, Description: e.FoodEntryDescription, Units: e.NumberOfUnits,
			Calories: e.Calories, Protein: e.Protein, Fat: e.Fat, Carbs: e.Carbs})
	}
	return map[string]any{"items": items}, nil
}

type coachActivity struct {
	Date      string   `json:"date"`
	Name      string   `json:"name"`
	Duration  int64    `json:"duration_seconds"`
	Strain    *float64 `json:"strain"`
	AverageHR *float64 `json:"average_hr_bpm"`
	Distance  *float64 `json:"distance_m"`
}

func (c *coachAPI) activities(r *http.Request, v coachView) (any, error) {
	if !v.link.Recovery {
		return nil, errCoachScope
	}
	if c.service.coach.activities == nil {
		return nil, errCoachProvider
	}
	if !c.whoop.Allow() {
		return nil, errCoachLimited
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	window := v.timeRange()
	// WHOOP treats a zero start as an open-ended range.
	if window.From.IsZero() {
		return nil, errCoachProvider
	}
	workouts, err := c.service.coach.activities(ctx, window)
	if err != nil {
		return nil, errCoachProvider
	}
	items := make([]coachActivity, 0, len(workouts))
	for _, a := range workouts {
		// Attribute overnight activities to their start date, as for FitLog sessions.
		if a.Start.Before(window.From) || !a.Start.Before(window.To) || !a.End.After(a.Start) || a.End.After(v.now) {
			continue
		}
		item := coachActivity{Date: a.Start.In(window.From.Location()).Format(time.DateOnly), Name: a.SportName,
			Duration: int64(a.End.Sub(a.Start) / time.Second), Distance: a.DistanceM}
		if a.HasStrain {
			item.Strain = &a.Strain
		}
		if a.AvgHR > 0 {
			item.AverageHR = &a.AvgHR
		}
		items = append(items, item)
	}
	return map[string]any{"items": items}, nil
}
