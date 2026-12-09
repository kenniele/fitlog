// Package weightadvice builds the personal training context for a read-only weight recommendation.
package weightadvice

import (
	"context"
	"fmt"
	"time"

	"fitlog/internal/controlcenter"
	"fitlog/internal/storage"
	"fitlog/internal/training"
	"fitlog/internal/training/progression"
)

type Report struct {
	Date      string     `json:"date"`
	Workout   string     `json:"workout"`
	Exercises []Exercise `json:"exercises"`
	Daily     []Day      `json:"daily"`
	Targets   Targets    `json:"targets"`
}

type Exercise struct {
	Name                string   `json:"name"`
	WeightKG            *float64 `json:"weight_kg"`
	LighterKG           *float64 `json:"lighter_kg,omitempty"`
	StackStepLB         int      `json:"stack_step_lb,omitempty"`
	TargetReps          int      `json:"target_reps,omitempty"`
	MinReps             int      `json:"min_reps,omitempty"`
	MaxReps             int      `json:"max_reps,omitempty"`
	WorkingSets         int      `json:"working_sets,omitempty"`
	TargetRIR           *float64 `json:"target_rir,omitempty"`
	StepKG              float64  `json:"step_kg,omitempty"`
	Reason              string   `json:"reason"`
	Bodyweight          bool     `json:"bodyweight"`
	Overridden          bool     `json:"overridden,omitempty"`
	Completed           bool     `json:"completed,omitempty"`
	PreviousDate        string   `json:"previous_date,omitempty"`
	PreviousWorkingSets []Set    `json:"previous_working_sets,omitempty"`
	PreviousNote        string   `json:"previous_note,omitempty"`
	CurrentWorkingSets  []Set    `json:"current_working_sets,omitempty"`
	CurrentNote         string   `json:"current_note,omitempty"`
}

type Set struct {
	WeightKG *float64 `json:"weight_kg"`
	Reps     int      `json:"reps"`
	RIR      *float64 `json:"rir"`
}

type Day struct {
	Date           string   `json:"date"`
	RecoveryScore  *float64 `json:"recovery_score"`
	SleepSeconds   *int64   `json:"sleep_seconds"`
	Strain         *float64 `json:"strain"`
	CaloriesKcal   *float64 `json:"calories_kcal"`
	ProteinG       *float64 `json:"protein_g"`
	FatG           *float64 `json:"fat_g"`
	CarbohydratesG *float64 `json:"carbohydrates_g"`
}

type Targets struct {
	CaloriesKcal    *float64 `json:"calories_kcal"`
	ProteinG        *float64 `json:"protein_g"`
	CarbohydratesG  *float64 `json:"carbohydrates_g"`
	SleepMinSeconds *int     `json:"sleep_min_seconds"`
}

type trainingReader interface {
	Program(context.Context, int64, int64) (training.Program, error)
	ActiveSession(context.Context, int64) (training.Session, error)
	ProgressionHistory(context.Context, int64, *int64, string, time.Time) (*storage.ProgressionHistory, error)
}

type dailyReader interface {
	Settings(context.Context, int64, string) (controlcenter.Settings, error)
	DailyWindow(context.Context, int64, controlcenter.DateRange, *time.Location) ([]controlcenter.DailyPoint, error)
}

type Service struct {
	training trainingReader
	journal  dailyReader
	loc      *time.Location
}

func New(workouts trainingReader, journal dailyReader, loc *time.Location) *Service {
	return &Service{training: workouts, journal: journal, loc: loc}
}

func (s *Service) Build(ctx context.Context, ownerID, templateID, activeSessionID int64, now time.Time) (Report, error) {
	if ownerID <= 0 || templateID < 0 || activeSessionID < 0 || (templateID == 0) == (activeSessionID == 0) {
		return Report{}, training.ErrNotFound
	}
	settings, err := s.journal.Settings(ctx, ownerID, s.loc.String())
	if err != nil {
		return Report{}, err
	}
	loc, err := time.LoadLocation(settings.Timezone)
	if err != nil {
		return Report{}, fmt.Errorf("use journal timezone: %w", err)
	}
	today := now.In(loc)
	report := Report{
		Date: today.Format(time.DateOnly),
		Targets: Targets{
			CaloriesKcal: settings.CalorieTargetKcal, ProteinG: settings.ProteinTargetG,
			CarbohydratesG: settings.CarbohydratesTargetG, SleepMinSeconds: settings.SleepTargetMinSeconds,
		},
	}
	if templateID > 0 {
		err = s.fromTemplate(ctx, ownerID, templateID, today, &report)
	} else {
		err = s.fromSession(ctx, ownerID, activeSessionID, loc, &report)
	}
	if err != nil {
		return Report{}, err
	}
	todayStart := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, loc)
	days := controlcenter.DateRange{From: todayStart.AddDate(0, 0, -2), To: todayStart}
	points, err := s.journal.DailyWindow(ctx, ownerID, days, loc)
	if err != nil {
		return Report{}, err
	}
	for _, p := range points {
		report.Daily = append(report.Daily, Day{
			Date: p.Date, RecoveryScore: p.RecoveryScore, SleepSeconds: p.SleepSeconds, Strain: p.DailyStrain,
			CaloriesKcal: p.CaloriesKcal, ProteinG: p.ProteinG, FatG: p.FatG, CarbohydratesG: p.CarbohydratesG,
		})
	}
	return report, nil
}

func (s *Service) fromTemplate(ctx context.Context, ownerID, id int64, today time.Time, report *Report) error {
	program, err := s.training.Program(ctx, ownerID, id)
	if err != nil {
		return err
	}
	report.Workout = program.Name
	for _, item := range program.ExerciseItems {
		previous, err := s.training.ProgressionHistory(ctx, ownerID, item.ExerciseID, item.Name, today)
		if err != nil {
			return err
		}
		ex := Exercise{Name: item.Name, StepKG: item.Prescription.WeightStepKG}
		ex.setHistory(previous, today.Location())
		if item.Prescription.Structured() {
			input := progression.Input{Exercise: item.Prescription.ProgressionConfig()}
			if previous != nil {
				input.History = []progression.PreviousSession{previous.PreviousSession}
			}
			rec, err := progression.New().Recommend(ctx, input)
			if err != nil {
				return fmt.Errorf("recommend weight for %q: %w", item.Name, err)
			}
			ex.setPlan(rec)
			ex.prescribe(item.Equipment, rec.Action)
		} else {
			ex.useLegacyWeight()
			ex.prescribe(item.Equipment, progression.ActionKeep)
		}
		report.Exercises = append(report.Exercises, ex)
	}
	return nil
}

func (s *Service) fromSession(ctx context.Context, ownerID, id int64, loc *time.Location, report *Report) error {
	session, err := s.training.ActiveSession(ctx, ownerID)
	if err != nil {
		return err
	}
	if id != session.ID || !session.Active() {
		return training.ErrNotFound
	}
	report.Workout = session.ProgramName
	for _, item := range session.Exercises {
		previous, err := s.training.ProgressionHistory(ctx, ownerID, item.ExerciseID, item.Name, session.StartedAt)
		if err != nil {
			return err
		}
		ex := Exercise{Name: item.Name, StepKG: item.WeightStepKG, Overridden: item.Overridden, Completed: item.Complete, CurrentNote: item.Note}
		ex.setHistory(previous, loc)
		for _, set := range item.WorkingSets() {
			if set.CompletedAt != nil && set.ActualReps != nil {
				ex.CurrentWorkingSets = append(ex.CurrentWorkingSets, Set{WeightKG: set.ActualWeightKG, Reps: *set.ActualReps, RIR: set.ActualRIR})
			}
		}
		if item.Structured() {
			ex.setPlan(item.Plan)
			if item.Overridden {
				ex.Reason = "Вес и повторы заданы тобой для этой тренировки."
				ex.Bodyweight = item.Plan.WeightKG == nil
			}
			ex.prescribe(item.Equipment, item.Plan.Action)
		} else {
			ex.useLegacyWeight()
			ex.prescribe(item.Equipment, progression.ActionKeep)
		}
		report.Exercises = append(report.Exercises, ex)
	}
	return nil
}

func (e *Exercise) setHistory(h *storage.ProgressionHistory, loc *time.Location) {
	if h == nil {
		return
	}
	e.PreviousDate = h.StartedAt.In(loc).Format(time.DateOnly)
	e.PreviousNote = h.Note
	for _, set := range h.Sets {
		if set.Type == progression.SetTypeWorking || set.Type == "" {
			e.PreviousWorkingSets = append(e.PreviousWorkingSets, Set{WeightKG: set.WeightKG, Reps: set.Reps, RIR: set.RIR})
		}
	}
}

func (e *Exercise) setPlan(p training.Recommendation) {
	e.WeightKG = p.WeightKG
	e.MinReps = p.MinReps
	e.MaxReps = p.MaxReps
	e.WorkingSets = p.WorkingSets
	e.TargetRIR = &p.TargetRIR
	e.Reason = p.Reason
	e.Bodyweight = p.WeightKG == nil && p.ReasonCode == progression.ReasonBodyweight
}

func (e *Exercise) useLegacyWeight() {
	e.Reason = "В программе нет стартового веса, рабочих подходов в истории пока нет."
	e.WorkingSets = max(1, len(e.PreviousWorkingSets))
	e.MinReps, e.MaxReps = 8, 8
	sets := e.PreviousWorkingSets
	if len(e.CurrentWorkingSets) > 0 {
		sets = e.CurrentWorkingSets
	}
	if len(sets) == 0 {
		return
	}
	last := sets[len(sets)-1]
	e.WeightKG = last.WeightKG
	e.Bodyweight = last.WeightKG == nil
	e.MinReps, e.MaxReps = last.Reps, last.Reps
	e.Reason = "Ориентир — последний выполненный рабочий подход. В программе нет заданной прогрессии."
}
