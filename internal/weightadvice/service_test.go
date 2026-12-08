package weightadvice

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"fitlog/internal/controlcenter"
	"fitlog/internal/storage"
	"fitlog/internal/training"
	"fitlog/internal/training/progression"
)

type journalFixture struct {
	*testing.T
	program  training.Program
	session  training.Session
	previous *storage.ProgressionHistory
}

func (j journalFixture) Program(_ context.Context, owner, id int64) (training.Program, error) {
	require.EqualValues(j.T, 11, owner)
	require.EqualValues(j.T, 22, id)
	return j.program, nil
}

func (j journalFixture) ActiveSession(_ context.Context, owner int64) (training.Session, error) {
	require.EqualValues(j.T, 11, owner)
	return j.session, nil
}

func (j journalFixture) ProgressionHistory(_ context.Context, owner int64, _ *int64, _ string, before time.Time) (*storage.ProgressionHistory, error) {
	require.EqualValues(j.T, 11, owner)
	require.False(j.T, before.IsZero())
	return j.previous, nil
}

func (j journalFixture) Settings(_ context.Context, owner int64, _ string) (controlcenter.Settings, error) {
	require.EqualValues(j.T, 11, owner)
	return controlcenter.Settings{Timezone: "Europe/Moscow"}, nil
}

func (j journalFixture) DailyWindow(_ context.Context, owner int64, r controlcenter.DateRange, _ *time.Location) ([]controlcenter.DailyPoint, error) {
	require.EqualValues(j.T, 11, owner)
	require.Equal(j.T, "2026-12-08", r.To.Format(time.DateOnly))
	calories := 0.0
	return []controlcenter.DailyPoint{{Date: "2026-12-08", CaloriesKcal: &calories}}, nil
}

func TestBuildTemplateWithProgressionAndIncompleteToday(t *testing.T) {
	weight := 60.0
	j := journalFixture{
		T: t,
		program: training.Program{Name: "День А", ExerciseItems: []training.ProgramExercise{{
			Name:         "Жим",
			Prescription: training.ExercisePrescription{WorkingSets: 2, Reps: training.RepRange{Min: 8, Max: 10}, Progression: "double", WeightStepKG: 2.5},
		}}},
		previous: &storage.ProgressionHistory{
			StartedAt: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC),
			PreviousSession: progression.PreviousSession{Sets: []progression.Set{
				{Type: progression.SetTypeWorking, WeightKG: &weight, Reps: 10},
				{Type: progression.SetTypeWorking, WeightKG: &weight, Reps: 10},
			}},
		},
	}
	got, err := New(j, j, time.UTC).Build(t.Context(), 11, 22, 0, time.Date(2026, 12, 7, 23, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	require.Equal(t, "День А", got.Workout)
	require.Equal(t, "2026-12-08", got.Date)
	require.Len(t, got.Exercises, 1)
	ex := got.Exercises[0]
	require.Equal(t, 62.5, *ex.WeightKG)
	require.Len(t, ex.PreviousWorkingSets, 2)
	require.Len(t, got.Daily, 1)
	require.Nil(t, got.Daily[0].RecoveryScore)
	require.NotNil(t, got.Daily[0].CaloriesKcal)
	require.Zero(t, *got.Daily[0].CaloriesKcal)
}

func TestBuildActiveOverrideAndStaleCallback(t *testing.T) {
	weight := 30.0
	day := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	j := journalFixture{T: t, session: training.Session{
		ID: 33, Status: "active", StartedAt: day, ProgramName: "Спина",
		Exercises: []training.SessionExercise{{
			Name: "Тяга", Overridden: true, WeightStepKG: 2.5,
			Plan: training.Recommendation{WeightKG: &weight, WorkingSets: 3, MinReps: 7, MaxReps: 9},
		}},
	}}
	service := New(j, j, time.UTC)
	got, err := service.Build(t.Context(), 11, 0, 33, day)
	require.NoError(t, err)
	require.Len(t, got.Exercises, 1)
	require.Equal(t, 30.0, *got.Exercises[0].WeightKG)
	require.True(t, got.Exercises[0].Overridden)
	require.Equal(t, 7, got.Exercises[0].MinReps)
	_, err = service.Build(t.Context(), 11, 0, 35, day)
	require.ErrorIs(t, err, training.ErrNotFound)
	_, err = service.Build(t.Context(), 11, 22, 33, day)
	require.Error(t, err)
}
