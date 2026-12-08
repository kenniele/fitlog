package bot

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	tele "gopkg.in/telebot.v3"

	"fitlog/internal/training"
)

type navigationRepo struct {
	training.Repository
	state   training.UIState
	session training.Session
}

func (r *navigationRepo) GetUIState(context.Context, int64) (training.UIState, error) {
	return r.state, nil
}
func (r *navigationRepo) SaveUIState(_ context.Context, s training.UIState) error {
	r.state = s
	return nil
}
func (r *navigationRepo) ActiveSession(context.Context, int64) (training.Session, error) {
	if !r.session.Active() {
		return training.Session{}, training.ErrNoActiveSession
	}
	return r.session, nil
}
func (*navigationRepo) ListPrograms(context.Context, int64) ([]training.Program, error) {
	return []training.Program{{ID: 13, PlanID: 9, Name: "День A"}}, nil
}

func (*navigationRepo) PreviousExercise(context.Context, int64, int64, string) (*training.PreviousExercise, error) {
	return nil, nil
}

func TestTrainingNavigation(t *testing.T) {
	edits := make(chan [][]string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bottest/answerCallbackQuery" {
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
			return
		}
		if r.URL.Path != "/bottest/editMessageText" {
			t.Errorf("unexpected Telegram request %s", r.URL.Path)
			return
		}
		var payload struct {
			Markup string `json:"reply_markup"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		var markup tele.ReplyMarkup
		if err := json.Unmarshal([]byte(payload.Markup), &markup); err != nil {
			t.Error(err)
		}
		var rows [][]string
		for _, row := range markup.InlineKeyboard {
			var buttons []string
			for _, btn := range row {
				buttons = append(buttons, btn.Data)
			}
			rows = append(rows, buttons)
		}
		edits <- rows
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":11}}`)
	}))
	defer server.Close()
	tb, err := tele.NewBot(tele.Settings{
		Offline: true, Synchronous: true, Token: "test", URL: server.URL, Client: server.Client(),
		OnError: func(err error, _ tele.Context) { t.Error(err) },
	})
	require.NoError(t, err)
	repo := &navigationRepo{
		state: training.UIState{OwnerID: 42, ChatID: 42, MessageID: 11},
		session: training.Session{
			ID: 5, OwnerID: 42, CurrentPosition: 1, Status: "active",
			Exercises: []training.SessionExercise{{ID: 7, Position: 1, Name: "Жим"}, {ID: 8, Position: 2, Name: "Тяга"}},
		},
	}
	b := &Bot{b: tb, ownerID: 42, deps: Deps{
		Training: training.NewUseCase(repo), Location: time.UTC, WeightReport: recordingReport{},
	}}
	b.registerHandlers()
	press := func(data string) [][]string {
		t.Helper()
		tb.ProcessUpdate(tele.Update{Callback: &tele.Callback{
			ID: "btn", Data: data, Sender: &tele.User{ID: 42},
			Message: &tele.Message{ID: 11, Chat: &tele.Chat{Type: tele.ChatPrivate, ID: 42}},
		}})
		select {
		case rows := <-edits:
			return rows
		default:
			t.Fatalf("no card after %q", data)
			return nil
		}
	}
	main := press("\f" + trainingCallbackContinue)
	require.Equal(t, [][]string{{"\ftraining_add_set|7", "\ftraining_add_warmup|7"}, {"\ftraining_finish_exercise|7"}, {"\ftraining_more|7"}}, main)
	more := press(main[2][0])
	require.Contains(t, more, []string{"\fweight_active|5"})
	require.Contains(t, more, []string{"\ftraining_delete|5"})
	require.Contains(t, more, []string{"\ftraining_note|7", "\ftraining_edit|5"})
	require.Contains(t, more, []string{"\ftraining_reorder"})
	require.Contains(t, more, []string{"\ftr_replace_page|7:1"})
	require.Equal(t, main, press(more[len(more)-1][0]))

	input := press(main[0][0])
	require.Equal(t, [][]string{{"\ftraining_cancel_set|7"}}, input)
	require.Equal(t, main, press(input[0][0]))
	require.Equal(t, training.InputNone, repo.state.Mode)

	repo.state.Mode = training.InputRIR
	repo.state.PendingSet = &training.PendingSet{}
	rir := press(main[2][0])
	require.Len(t, rir, 3)
	require.Equal(t, []string{"\ftraining_cancel_set|7"}, rir[2])
	require.NotNil(t, repo.state.PendingSet)

	repo.session.Status = "finished"
	home := press("\f" + trainingCallbackHome)
	require.Equal(t, [][]string{{"\ftraining_start"}, {"\fweight_pick"}, {"\ftraining_programs", "\ftraining_history"}}, home)
	plans := press(home[2][0])
	require.Contains(t, plans, []string{"\ftraining_import", "\ftraining_exercises"})
}
