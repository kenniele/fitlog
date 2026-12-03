package bot

import (
	"context"
	"fmt"
	"html"
	"time"

	tele "gopkg.in/telebot.v3"
)

const (
	mcpConnect       = "mcp_connect"
	mcpRevoke        = "mcp_revoke"
	mcpRevokeConfirm = "mcp_revoke_confirm"
	mcpRevokeCancel  = "mcp_revoke_cancel"
)

type personalMCP interface {
	IssueLoginCode(context.Context, int64) (string, error)
	RevokePersonal(context.Context, int64) error
}

func (b *Bot) registerProfileMCPHandlers() {
	b.b.Handle(&tele.Btn{Unique: mcpConnect}, b.handleMCPConnect)
	b.b.Handle(&tele.Btn{Unique: mcpRevoke}, b.handleMCPRevoke)
	b.b.Handle(&tele.Btn{Unique: mcpRevokeConfirm}, b.handleMCPRevokeConfirm)
	b.b.Handle(&tele.Btn{Unique: mcpRevokeCancel}, func(c tele.Context) error {
		_ = c.Respond()
		return c.Edit("Отзыв доступа MCP отменён.")
	})
}

func (b *Bot) handleMCPConnect(c tele.Context) error {
	_ = c.Respond()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	code, err := b.deps.MCP.IssueLoginCode(ctx, c.Sender().ID)
	if err != nil {
		return fmt.Errorf("issue personal MCP login code: %w", err)
	}

	text := fmt.Sprintf("Добавьте сервер FitLog в своём MCP-клиенте и выберите авторизацию OAuth.\n\nАдрес сервера\n<code>%s/mcp</code>\n\nОдноразовый код на 10 минут\n<code>%s</code>\n\nКогда клиент откроет страницу входа FitLog, вставьте код и подтвердите доступ. Клиент получит разрешение на чтение ваших данных, включая тренировки, показатели здоровья и питание.",
		html.EscapeString(b.deps.PublicBaseURL), html.EscapeString(code))
	text += "\n\n" + fmt.Sprintf(`<a href="%s/guides/mcp.html">Как подключить ChatGPT или Claude</a>`, html.EscapeString(b.deps.PublicBaseURL))
	return c.Send(text, &tele.SendOptions{ParseMode: tele.ModeHTML, DisableWebPagePreview: true, DisableNotification: true})
}

func (b *Bot) handleMCPRevoke(c tele.Context) error {
	_ = c.Respond()
	menu := &tele.ReplyMarkup{}
	menu.Inline(menu.Row(menu.Data("Да, отозвать доступ", mcpRevokeConfirm), menu.Data("Отмена", mcpRevokeCancel)))
	return c.Send("Отозвать доступ ко всем вашим личным подключениям MCP? На всех устройствах для нового подключения потребуется снова пройти вход.", menu)
}

func (b *Bot) handleMCPRevokeConfirm(c tele.Context) error {
	_ = c.Respond()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := b.deps.MCP.RevokePersonal(ctx, c.Sender().ID); err != nil {
		return fmt.Errorf("revoke personal MCP connections: %w", err)
	}
	return c.Edit("Доступ личных подключений MCP отозван на всех устройствах.")
}
