package bot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
	tele "gopkg.in/telebot.v3"

	"fitlog/internal/chatgpt"

	"fitlog/internal/training"
	"fitlog/internal/weightadvice"
)

type stubWeightModel struct {
	output string
	err    error
	input  []byte
}

func (m *stubWeightModel) Advise(_ context.Context, _ string, input []byte) (string, error) {
	m.input = input
	return m.output, m.err
}

func TestWeightAdviceAdjustsOneStepAndPreservesFallback(t *testing.T) {
	kg, lighter := 60.0, 57.5
	report := weightadvice.Report{Workout: "День A", Exercises: []weightadvice.Exercise{{Name: "Жим", WeightKG: &kg, StepKG: 2.5, LighterKG: &lighter, TargetReps: 8, WorkingSets: 3, MinReps: 8, MaxReps: 10, Reason: "Расчёт по прошлой тренировке."}}}
	model := &stubWeightModel{output: `[{"index":1,"action":"lighter","reps":9,"reason":"Учитываю сон и последние подходы."}]`}
	b := &Bot{deps: Deps{WeightModel: model, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	messages := b.weightAdviceMessages(t.Context(), report)
	require.Len(t, messages, 1)
	require.Contains(t, messages[0], "57.5 кг · 3 подх. × 9 повт.")
	require.Contains(t, messages[0], "Учитываю сон и последние подходы.")
	require.JSONEq(t, string(mustReportJSON(t, report)), string(model.input))
	require.Equal(t, 60.0, *report.Exercises[0].WeightKG)

	for _, output := range []string{"[]", "broken", `[{"index":1,"action":"keep","reps":15,"reason":"ok"}]`, `[{"index":1,"action":"keep","reason":"ok"}]`, `[{"index":7,"action":"keep","reason":"ok"}]`, `[{"index":1,"action":"increase","reason":"ok"}]`} {
		model.output = output
		got := b.weightAdviceMessages(t.Context(), report)
		require.Contains(t, got[0], "60 кг · 3 подх. × 8 повт.")
		require.Contains(t, got[0], report.Exercises[0].Reason)
	}
	model.err = chatgpt.ErrReconnect
	require.Contains(t, b.weightAdviceMessages(t.Context(), report)[0], "заново")
	model.err = chatgpt.ErrUsageLimit
	require.Contains(t, b.weightAdviceMessages(t.Context(), report)[0], "лимит")
	model.err = errors.New("service unavailable")
	require.Contains(t, b.weightAdviceMessages(t.Context(), report)[0], "60 кг")
	b.deps.WeightModel = nil
	require.Contains(t, b.weightAdviceMessages(t.Context(), report)[0], "ChatGPT не подключён")
}

func mustReportJSON(t *testing.T, report weightadvice.Report) []byte {
	t.Helper()
	data, err := json.Marshal(report)
	require.NoError(t, err)
	return data
}

func TestWeightAdviceUnknownAndBodyweightAreDistinct(t *testing.T) {
	require.Contains(t, formatWeightExercise(1, weightadvice.Exercise{Name: "Жим"}, weightDecision{}), "вес пока неизвестен")
	require.Contains(t, formatWeightExercise(1, weightadvice.Exercise{Name: "Отжимания", Bodyweight: true}, weightDecision{}), "Собственный вес")
	kg := 50.0
	model := &stubWeightModel{output: `[{"index":1,"action":"lighter","reason":"Легче."}]`}
	for _, exercise := range []weightadvice.Exercise{
		{WeightKG: &kg, StepKG: 2.5, Overridden: true},
		{WeightKG: &kg, StepKG: 2.5, Completed: true},
		{WeightKG: &kg, StepKG: 0},
		{WeightKG: &kg, StepKG: 50},
		{StepKG: 2.5},
	} {
		_, err := requestWeightDecisions(t.Context(), model, weightadvice.Report{Exercises: []weightadvice.Exercise{exercise}})
		require.Error(t, err)
	}
}

func TestWeightAdviceFitsTelegramAndKeepsAllExercises(t *testing.T) {
	report := weightadvice.Report{Workout: strings.Repeat("💪", 1600)}
	for range 50 {
		report.Exercises = append(report.Exercises, weightadvice.Exercise{Name: strings.Repeat("💪", 1200)})
	}
	messages := (&Bot{}).weightAdviceMessages(t.Context(), report)
	require.Greater(t, len(messages), 1)
	for _, msg := range messages {
		require.True(t, utf8.ValidString(msg))
		require.LessOrEqual(t, len(msg), 4000)
	}
	require.Equal(t, 50, strings.Count(strings.Join(messages, "\n"), "Стартовый вес пока неизвестен"))
}

func TestWeightPickerPreviewsWithoutStarting(t *testing.T) {
	programs := make([]training.Program, 6)
	for i := range programs {
		programs[i] = training.Program{ID: int64(i + 1), Name: "День А", PlanName: "План"}
	}
	_, markup := weightPicker(programs, 1)
	require.Equal(t, weightTemplate, markup.InlineKeyboard[0][0].Unique)
	require.Equal(t, "1", markup.InlineKeyboard[0][0].Data)
	require.Equal(t, "План · День А", markup.InlineKeyboard[0][0].Text)
	require.Equal(t, weightPick, markup.InlineKeyboard[5][0].Unique)
	_, markup = weightPicker(programs, 2)
	require.Equal(t, "6", markup.InlineKeyboard[0][0].Data)
}

type weightCardRepository struct{ training.Repository }

func (weightCardRepository) GetUIState(context.Context, int64) (training.UIState, error) {
	return training.UIState{OwnerID: 42, ChatID: 42, MessageID: 11}, nil
}

type recordingReport struct {
	calls chan weightJob
}

func (r recordingReport) Build(_ context.Context, owner, template, active int64, _ time.Time) (weightadvice.Report, error) {
	if owner != 42 {
		return weightadvice.Report{}, errors.New("wrong owner")
	}
	r.calls <- weightJob{templateID: template, activeID: active}
	kg := 27.5
	return weightadvice.Report{Workout: "День Б", Exercises: []weightadvice.Exercise{{Name: "Тяга", WeightKG: &kg, TargetReps: 8, WorkingSets: 3, MinReps: 8, MaxReps: 10}}}, nil
}

func TestWeightButtonRoutesDeliverAdviceOnlyForCurrentCard(t *testing.T) {
	sent := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bottest/answerCallbackQuery" {
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
			return
		}
		if r.URL.Path != "/bottest/sendMessage" {
			t.Errorf("unexpected Telegram request %s", r.URL.Path)
			return
		}
		var payload struct{ Text string }
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		sent <- payload.Text
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":12}}`)
	}))
	defer server.Close()
	tb, err := tele.NewBot(tele.Settings{Offline: true, Synchronous: true, Token: "test", URL: server.URL, Client: server.Client(), OnError: func(err error, _ tele.Context) { t.Error(err) }})
	require.NoError(t, err)
	source := recordingReport{calls: make(chan weightJob, 1)}
	b := &Bot{b: tb, ownerID: 42, deps: Deps{Training: training.NewUseCase(weightCardRepository{}), WeightReport: source}, weightJobs: make(chan weightJob, 1)}
	tb.Use(privateChat)
	b.registerHandlers()
	press := func(callback string, messageID int) {
		tb.ProcessUpdate(tele.Update{Callback: &tele.Callback{ID: "btn", Sender: &tele.User{ID: 42}, Message: &tele.Message{ID: messageID, Chat: &tele.Chat{Type: tele.ChatPrivate, ID: 42}}, Data: "\f" + callback + "|27"}})
	}
	press(weightTemplate, 10)
	require.Empty(t, b.weightJobs)
	for _, item := range []struct {
		callback string
		expected weightJob
	}{
		{weightTemplate, weightJob{templateID: 27}},
		{weightActive, weightJob{activeID: 27}},
	} {
		press(item.callback, 11)
		require.Len(t, b.weightJobs, 1)
		b.sendWeightAdvice(t.Context(), <-b.weightJobs)
		require.Equal(t, item.expected, <-source.calls)
		require.Contains(t, <-sent, "Тяга — 27.5 кг · 3 подх. × 8 повт.")
	}
}

func TestWeightAdviceShowsPinAndRemainingWork(t *testing.T) {
	kg := 77.0
	ex := weightadvice.Exercise{Name: "Тяга блока", WeightKG: &kg, StackStepLB: 10, WorkingSets: 3, TargetReps: 12,
		CurrentWorkingSets: []weightadvice.Set{{WeightKG: &kg, Reps: 12}},
	}
	require.Equal(t, "1. Тяга блока — 170 lb (≈ 77 кг) · 2 подх. × 12 повт.", formatWeightExercise(1, ex, weightDecision{}))
}

func TestModelCannotSpecifyAnAlternativePrescriptionInNumbers(t *testing.T) {
	kg := 18.0
	report := weightadvice.Report{Exercises: []weightadvice.Exercise{{Name: "Махи", WeightKG: &kg, WorkingSets: 3, TargetReps: 10, MinReps: 10, MaxReps: 15}}}
	model := &stubWeightModel{output: `[{"index":1,"action":"keep","reps":12,"reason":"Возьми 17 кг на 10–15 повторений."}]`}
	b := &Bot{deps: Deps{WeightModel: model}}
	msg := b.weightAdviceMessages(t.Context(), report)
	require.Contains(t, msg[0], "18 кг · 3 подх. × 12 повт.")
	require.NotContains(t, msg[0], "17 кг")
	require.NotContains(t, msg[0], "10–15")
}
