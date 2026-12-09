//go:build integration

package weightadvice

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"fitlog/internal/controlcenter"
	"fitlog/internal/storage"
	"fitlog/internal/training"
)

func TestJournalPreviewMatchesSessionAndIsReadOnly(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := t.Context()
	pool, err := storage.NewPool(ctx, dsn)
	require.NoError(t, err)
	defer pool.Close()
	ownerID := time.Now().UnixNano()
	defer func() {
		for _, table := range []string{"training_sessions", "training_programs", "training_exercises"} {
			_, cleanupErr := pool.Exec(ctx, "DELETE FROM "+table+" WHERE owner_id=$1", ownerID)
			if cleanupErr != nil {
				t.Errorf("clean up %s: %v", table, cleanupErr)
			}
		}
	}()
	repo := storage.NewTrainingRepo(pool)
	weight := 40.0
	plan := training.ProgramInput{
		Name: "День A", Exercises: []string{"Тяга", "Отжимания"},
		Prescriptions: []training.ExercisePrescription{{
			WorkingSets: 1, Reps: training.RepRange{Min: 8, Max: 10}, Progression: "double",
			WeightStepKG: 2.5, StartingWeight: &weight,
		}},
	}
	require.NoError(t, repo.ReplacePrograms(ctx, ownerID, []training.ProgramInput{plan}))
	templates, err := repo.ListPrograms(ctx, ownerID)
	require.NoError(t, err)
	require.Len(t, templates, 1)
	id := templates[0].ID
	_, err = pool.Exec(ctx, "UPDATE training_exercises SET equipment='dumbbell' WHERE id=$1 AND owner_id=$2", templates[0].ExerciseItems[0].ExerciseID, ownerID)
	require.NoError(t, err)
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	_, err = repo.StartSession(ctx, ownerID, id, start)
	require.NoError(t, err)
	_, err = repo.AddSet(ctx, ownerID, training.SetInput{Type: training.SetTypeWorking, WeightKG: &weight, Reps: 10, CompletedAt: start.Add(time.Minute)})
	require.NoError(t, err)
	_, err = repo.FinishCurrentExercise(ctx, ownerID, start.Add(2*time.Minute))
	require.NoError(t, err)
	_, err = repo.AddSet(ctx, ownerID, training.SetInput{Type: training.SetTypeWorking, Reps: 9, CompletedAt: start.Add(3 * time.Minute)})
	require.NoError(t, err)
	_, err = repo.FinishCurrentExercise(ctx, ownerID, start.Add(4*time.Minute))
	require.NoError(t, err)
	now := start.AddDate(0, 0, 4)
	service := New(repo, controlcenter.NewRepository(pool), time.UTC)
	report, err := service.Build(ctx, ownerID, id, 0, now)
	require.NoError(t, err)
	require.Len(t, report.Exercises, 2)
	require.Equal(t, 42.0, *report.Exercises[0].WeightKG)
	require.Equal(t, 2.0, report.Exercises[0].StepKG)
	require.Equal(t, 8, report.Exercises[0].TargetReps)
	require.Len(t, report.Exercises[0].PreviousWorkingSets, 1)
	require.True(t, report.Exercises[1].Bodyweight)
	require.Len(t, report.Daily, 3)
	require.Nil(t, report.Daily[2].CaloriesKcal)
	_, err = repo.ActiveSession(ctx, ownerID)
	require.ErrorIs(t, err, training.ErrNoActiveSession)
	_, err = service.Build(ctx, ownerID+1, id, 0, now)
	require.ErrorIs(t, err, training.ErrNotFound)
	session, err := repo.StartSession(ctx, ownerID, id, now)
	require.NoError(t, err)
	active, err := service.Build(ctx, ownerID, 0, session.ID, now)
	require.NoError(t, err)
	require.Equal(t, report.Exercises, active.Exercises)
	after, err := repo.ActiveSession(ctx, ownerID)
	require.NoError(t, err)
	require.Equal(t, session, after)
}
