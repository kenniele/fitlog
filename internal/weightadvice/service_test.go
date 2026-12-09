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

func TestAdviceUsesEquipmentIncrementInsteadOfOldTemplateStep(t *testing.T) {
	for _, tt := range []struct {
		name       string
		base, want float64
	}{
		{"Тяга вертикального блока широким хватом", 72.5, 77},
		{"Махи гантелями в стороны", 16, 18},
		{"Сгибания на бицепс с супинацией (опц.)", 16, 18},
		{"Жим штанги лёжа", 82.5, 87.5},
		{"Сведения в тренажёре «бабочка»", 50, 55},
	} {
		t.Run(tt.name, func(t *testing.T) {
			day := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
			plan := training.ExercisePrescription{WorkingSets: 1, Reps: training.RepRange{Min: 10, Max: 15}, WeightStepKG: 1, Progression: "double"}
			j := journalFixture{T: t,
				program:  training.Program{ExerciseItems: []training.ProgramExercise{{Name: tt.name, Prescription: plan}}},
				previous: &storage.ProgressionHistory{PreviousSession: progression.PreviousSession{Sets: []progression.Set{{WeightKG: &tt.base, Reps: 15}}}},
			}
			service := New(j, j, time.UTC)
			preview, err := service.Build(t.Context(), 11, 22, 0, day)
			require.NoError(t, err)
			require.Equal(t, tt.want, *preview.Exercises[0].WeightKG)

			snapshot, err := progression.New().Recommend(t.Context(), progression.Input{Exercise: plan.ProgressionConfig(), History: []progression.PreviousSession{j.previous.PreviousSession}})
			require.NoError(t, err)
			j.session = training.Session{ID: 33, Status: "active", StartedAt: day, Exercises: []training.SessionExercise{{Name: tt.name, WeightStepKG: 1, Plan: snapshot}}}
			active, err := New(j, j, time.UTC).Build(t.Context(), 11, 0, 33, day)
			require.NoError(t, err)
			require.Equal(t, preview.Exercises[0], active.Exercises[0])
		})
	}
}

func TestRepeatableRepTargetAndRemainingSets(t *testing.T) {
	kg, rir := 18.0, 2.0
	e := Exercise{
		WeightKG: &kg, MinReps: 10, MaxReps: 15, WorkingSets: 3, TargetRIR: &rir,
		PreviousWorkingSets: []Set{{WeightKG: &kg, Reps: 14}, {WeightKG: &kg, Reps: 12}, {WeightKG: &kg, Reps: 13}},
	}
	e.prescribe("dumbbell", progression.ActionKeep)
	require.Equal(t, 13, e.TargetReps)
	lowRIR := 1.0
	e.PreviousWorkingSets[2].RIR = &lowRIR
	require.Equal(t, 12, e.exactReps())

	lighter := 16.0
	e.CurrentWorkingSets = []Set{{WeightKG: &lighter, Reps: 11}}
	e.prescribe("dumbbell", progression.ActionKeep)
	require.Equal(t, 16.0, *e.WeightKG)
	require.Equal(t, 11, e.TargetReps)
	e.CurrentWorkingSets = append(e.CurrentWorkingSets, e.CurrentWorkingSets[0], e.CurrentWorkingSets[0])
	e.prescribe("dumbbell", progression.ActionKeep)
	require.True(t, e.Completed)
}

func TestStackScaleAndLowestPlate(t *testing.T) {
	for _, tt := range []struct {
		base, configured float64
		lb, nextLB       int
		nextKG           float64
	}{
		{81.5, 1, 180, 190, 86.1},
		{40.8, 1, 90, 100, 45.3},
		{77, 2.27, 170, 175, 79.3},
		{52.1, 1, 115, 120, 54.4},
		{50, 1, 0, 0, 55},
	} {
		e := Exercise{Name: "Тяга блока", WeightKG: &tt.base, StepKG: tt.configured}
		e.chooseLoads("", progression.ActionKeep)
		require.Equal(t, tt.lb, e.StackPounds(*e.WeightKG), "base %v", tt.base)
		next := e.adjacentWeight(tt.base, 1)
		require.Equal(t, tt.nextKG, next, "base %v", tt.base)
		require.Equal(t, tt.nextLB, e.StackPounds(next), "base %v", tt.base)
	}
	first := 4.5
	e := Exercise{Name: "Тяга блока", WeightKG: &first, StepKG: 1}
	e.chooseLoads("", progression.ActionKeep)
	require.Nil(t, e.LighterKG)

	e = Exercise{Name: "Подтягивания в гравитроне", WeightKG: &first, StepKG: 1}
	e.chooseLoads("machine", progression.ActionKeep)
	require.Nil(t, e.LighterKG)
}

func TestLegacyFirstWorkoutHasFinitePlan(t *testing.T) {
	e := Exercise{Name: "Скручивания на наклонной платформе"}
	e.useLegacyWeight()
	e.prescribe("", progression.ActionKeep)
	require.True(t, e.Bodyweight)
	require.Equal(t, 1, e.WorkingSets)
	require.Equal(t, 8, e.TargetReps)

	e.CurrentWorkingSets = []Set{{Reps: 8}}
	e.useLegacyWeight()
	e.prescribe("", progression.ActionKeep)
	require.True(t, e.Completed)
}

func TestMissedRepFloorReducesOneAvailablePlate(t *testing.T) {
	kg := 77.0
	e := Exercise{Name: "Тяга блока", StepKG: 1, WorkingSets: 2, MinReps: 10, MaxReps: 15, WeightKG: &kg,
		PreviousWorkingSets: []Set{{WeightKG: &kg, Reps: 8}, {WeightKG: &kg, Reps: 7}},
	}
	e.prescribe("", progression.ActionKeep)
	require.Equal(t, 72.5, *e.WeightKG)
	require.Equal(t, 160, e.StackPounds(*e.WeightKG))
	require.Nil(t, e.LighterKG)
	require.Equal(t, 10, e.TargetReps)
}
