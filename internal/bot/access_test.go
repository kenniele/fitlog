package bot

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	tele "gopkg.in/telebot.v3"

	"fitlog/internal/applehealth"
	"fitlog/internal/training"
)

// A new user should be offered only workflows usable in their personal chat.
func TestDefaultCommandsAreGuestWorkflows(t *testing.T) {
	var names []string
	for _, command := range botCommands() {
		names = append(names, command.Text)
	}
	require.ElementsMatch(t, []string{"profile", "import_program"}, names)
}

type profileHistory struct {
	training.Repository
}

func (profileHistory) RecentSessions(_ context.Context, ownerID int64, _, _ int) ([]training.Session, int, error) {
	if ownerID == 42 {
		return []training.Session{{ProgramName: "Тяга", StartedAt: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}}, 7, nil
	}
	return nil, 0, nil
}

type profileHealth struct{}

func (profileHealth) IssueLink(_ context.Context, id int64) (string, error) {
	return "/apple-health#setup-for-" + strconv.FormatInt(id, 10), nil
}

func (profileHealth) Profile(_ context.Context, id int64) (applehealth.Profile, error) {
	if id == 43 {
		return applehealth.Profile{}, nil
	}
	return applehealth.Profile{Status: applehealth.Status{Enabled: true}, Readings: []applehealth.Reading{{Metric: applehealth.RestingHeartRate, Value: 55, Date: "2026-11-29"}}}, nil
}

func TestPrivateBotRoutes(t *testing.T) {
	var replies []string
	var profileURLs []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Text        string
			ReplyMarkup string `json:"reply_markup"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		replies = append(replies, payload.Text)
		if payload.ReplyMarkup != "" {
			var markup tele.ReplyMarkup
			require.NoError(t, json.Unmarshal([]byte(payload.ReplyMarkup), &markup))
			if len(markup.InlineKeyboard) > 0 {
				profileURLs = append(profileURLs, markup.InlineKeyboard[0][0].URL)
			}
		}
		if r.URL.Path == "/bottest/answerCallbackQuery" {
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
			return
		}
		require.Equal(t, "/bottest/sendMessage", r.URL.Path)
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1}}`)
	}))
	defer server.Close()
	tb, err := tele.NewBot(tele.Settings{Offline: true, Synchronous: true, Token: "test", URL: server.URL, Client: server.Client(), OnError: func(err error, _ tele.Context) { t.Error(err) }})
	require.NoError(t, err)
	b := &Bot{b: tb, ownerID: 42, deps: Deps{Location: time.UTC, Training: training.NewUseCase(profileHistory{}), AppleHealth: profileHealth{}, PublicBaseURL: "https://fitlog.example"}}
	tb.Use(privateChat)
	b.registerHandlers()
	send := func(id int64, text string, chat *tele.Chat) {
		tb.ProcessUpdate(tele.Update{Message: &tele.Message{Sender: &tele.User{ID: id, FirstName: "Алекс"}, Chat: chat, Text: text}})
	}
	guest := &tele.Chat{ID: 43, Type: tele.ChatPrivate}
	for _, text := range []string{HealthButton, NutritionButton, ArticleButton, "/info 2026-11-29", "/health_summary", "/nutrition_analysis", "/connect_fatsecret"} {
		send(43, text, guest)
	}
	for _, cb := range []string{trainingCallbackPublish, trainingCallbackPublishChannel, "weight_pick", "weight_template", "weight_active"} {
		tb.ProcessUpdate(tele.Update{Callback: &tele.Callback{ID: "cb", Sender: &tele.User{ID: 43}, Message: &tele.Message{ID: 1, Chat: guest}, Data: "\f" + cb + "|1"}})
	}
	require.Len(t, replies, 12)
	for _, reply := range replies {
		require.Equal(t, "Этот раздел доступен только владельцу.", reply)
	}
	replies = nil
	send(42, "/info", &tele.Chat{ID: -1, Type: tele.ChatGroup})
	send(42, "/profile", guest)
	require.Empty(t, replies)
	send(42, "/profile", &tele.Chat{ID: 42, Type: tele.ChatPrivate})
	send(43, ProfileButton, guest)
	require.Len(t, replies, 2)
	require.Contains(t, replies[0], "Завершено тренировок: 7")
	require.Contains(t, replies[0], "30.11.2026 · Тяга")
	require.Contains(t, replies[1], "Завершено тренировок: 0")
	require.NotContains(t, replies[1], "Тяга")
	require.Contains(t, replies[0], "55 уд/мин")
	require.NotContains(t, replies[1], "55 уд/мин")
	require.Equal(t, []string{"https://fitlog.example/apple-health#setup-for-42", "https://fitlog.example/apple-health#setup-for-43"}, profileURLs)
}

func TestRoleMenus(t *testing.T) {
	menu := mainMenu(false)
	require.True(t, menu.IsPersistent)
	require.Len(t, menu.ReplyKeyboard, 1)
	require.Len(t, menu.ReplyKeyboard[0], 2)
	require.Equal(t, TrainingButton, menu.ReplyKeyboard[0][0].Text)
	require.Equal(t, ProfileButton, menu.ReplyKeyboard[0][1].Text)
	require.Len(t, mainMenu(true).ReplyKeyboard, 3)
	require.Len(t, ownerCommands(), 6)
}
