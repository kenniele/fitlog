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

type profileMCPStub struct {
	issued  []int64
	revoked []int64
}

func (s *profileMCPStub) IssueLoginCode(_ context.Context, id int64) (string, error) {
	s.issued = append(s.issued, id)
	return "example-code", nil
}

func (s *profileMCPStub) RevokePersonal(_ context.Context, id int64) error {
	s.revoked = append(s.revoked, id)
	return nil
}

func TestProfileMCPConnection(t *testing.T) {
	var messages []string
	var keyboards []string
	var protected string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bottest/answerCallbackQuery" {
			_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
			return
		}
		var payload struct {
			Text        string
			ReplyMarkup string `json:"reply_markup"`
			Protected   string `json:"protect_content"`
			ChatID      string `json:"chat_id"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		require.Equal(t, "43", payload.ChatID)
		messages = append(messages, payload.Text)
		keyboards = append(keyboards, payload.ReplyMarkup)
		protected = payload.Protected
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1}}`)
	}))
	defer server.Close()
	tb, err := tele.NewBot(tele.Settings{Offline: true, Synchronous: true, Token: "test", URL: server.URL, Client: server.Client(), OnError: func(err error, _ tele.Context) { t.Error(err) }})
	require.NoError(t, err)
	mcp := &profileMCPStub{}
	b := &Bot{b: tb, ownerID: 42, deps: Deps{MCP: mcp, Training: training.NewUseCase(profileHistory{}), Location: time.UTC, PublicBaseURL: "https://fitlog.example", AppleHealth: profileHealth{}}}
	tb.Use(privateChat)
	b.registerHandlers()
	guest := &tele.User{ID: 43}
	chat := &tele.Chat{ID: 43, Type: tele.ChatPrivate}
	profile := func() {
		tb.ProcessUpdate(tele.Update{Message: &tele.Message{ID: 1, Sender: guest, Chat: chat, Text: "/profile"}})
	}
	click := func(id string, chat *tele.Chat) {
		tb.ProcessUpdate(tele.Update{Callback: &tele.Callback{ID: "test", Sender: guest, Message: &tele.Message{ID: 1, Chat: chat}, Data: "\f" + id}})
	}
	profile()
	require.Contains(t, keyboards[0], "Подключить MCP")
	require.Contains(t, keyboards[0], "https://fitlog.example/apple-health#setup-for-43")
	require.Empty(t, mcp.issued)
	for _, id := range []string{"mcp_connect", "mcp_revoke", "mcp_revoke_confirm"} {
		click(id, &tele.Chat{ID: -2, Type: tele.ChatGroup})
		click(id, &tele.Chat{ID: 42, Type: tele.ChatPrivate})
	}
	require.Empty(t, mcp.issued)
	require.Empty(t, mcp.revoked)
	require.Len(t, messages, 1)
	click("mcp_connect", chat)
	require.Equal(t, []int64{43}, mcp.issued)
	require.Contains(t, messages[1], "https://fitlog.example/mcp")
	require.Contains(t, messages[1], "example-code")
	require.Contains(t, messages[1], "10 минут")
	require.Contains(t, messages[1], "чтение")
	require.Empty(t, protected, "Telegram disables copying of login codes in protected messages")
	click("mcp_revoke", chat)
	require.Empty(t, mcp.revoked)
	require.Contains(t, keyboards[2], "mcp_revoke_confirm")
	click("mcp_revoke_cancel", chat)
	require.Empty(t, mcp.revoked)
	click("mcp_revoke", chat)
	click("mcp_revoke_confirm", chat)
	require.Equal(t, []int64{43}, mcp.revoked)
	b.deps.AppleHealth = nil
	profile()
	require.Contains(t, keyboards[len(keyboards)-1], "Подключить MCP")
	b.deps.MCP = nil
	profile()
	require.NotContains(t, keyboards[len(keyboards)-1], "MCP")
}
