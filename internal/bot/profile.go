package bot

import (
	"context"
	"fmt"
	"strings"
	"time"

	tele "gopkg.in/telebot.v3"

	"fitlog/internal/applehealth"
)

type appleHealthProfiles interface {
	IssueLink(context.Context, int64) (string, error)
	Profile(context.Context, int64) (applehealth.Profile, error)
}

func (b *Bot) handleProfile(c tele.Context) error {
	user := c.Sender()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	history, err := b.deps.Training.History(ctx, user.ID, 1, 1)
	if err != nil {
		return fmt.Errorf("load profile history: %w", err)
	}
	name := strings.TrimSpace(user.FirstName + " " + user.LastName)
	if user.Username != "" {
		name += " (@" + user.Username + ")"
	}
	text := fmt.Sprintf("👤 Мой профиль\n%s\n\nЗавершено тренировок: %d", name, history.TotalItems)
	if len(history.Items) > 0 {
		last := history.Items[0]
		text += fmt.Sprintf("\nПоследняя: %s · %s", last.StartedAt.In(b.deps.Location).Format("02.01.2006"), last.ProgramName)
	} else {
		text += "\nПосле первой завершённой тренировки здесь появятся её дата и название."
	}
	menu := &tele.ReplyMarkup{}
	var rows []tele.Row
	if b.deps.AppleHealth != nil {
		details, button, err := b.appleHealthProfile(ctx, user.ID, menu)
		if err != nil {
			return err
		}
		text += details
		rows = append(rows, menu.Row(button))
	}
	if b.deps.MCP != nil {
		rows = append(rows,
			menu.Row(menu.Data("Подключить MCP", mcpConnect)),
			menu.Row(menu.Data("Отозвать доступ MCP", mcpRevoke)),
		)
	}
	if len(rows) == 0 {
		return c.Send(text, mainMenu(user.ID == b.ownerID))
	}
	menu.Inline(rows...)
	return c.Send(text, menu)
}

func (b *Bot) appleHealthProfile(ctx context.Context, userID int64, menu *tele.ReplyMarkup) (string, tele.Btn, error) {
	profile, err := b.deps.AppleHealth.Profile(ctx, userID)
	if err != nil {
		return "", tele.Btn{}, fmt.Errorf("load Apple Health profile: %w", err)
	}
	path, err := b.deps.AppleHealth.IssueLink(ctx, userID)
	if err != nil {
		return "", tele.Btn{}, fmt.Errorf("issue Apple Health link: %w", err)
	}
	var text string
	label := "Подключить Apple Health"
	if profile.Enabled {
		label = "Настроить Apple Health"
		if profile.LastSyncedAt == nil {
			text += "\n\nApple Health · ожидает первого измерения"
		} else {
			text += "\n\nApple Health · последняя синхронизация " + profile.LastSyncedAt.In(b.deps.Location).Format("02.01.2006 15:04")
		}
	} else if len(profile.Readings) > 0 {
		text += "\n\nApple Health · отключено"
	}
	for _, reading := range profile.Readings {
		if reading.Metric == applehealth.RestingHeartRate {
			text += fmt.Sprintf("\nПульс в покое · %g уд/мин (%s)", reading.Value, reading.Date)
		} else {
			text += fmt.Sprintf("\nЧастота дыхания · %g дых/мин (%s)", reading.Value, reading.Date)
		}
	}
	return text, menu.URL(label, b.deps.PublicBaseURL+path), nil
}
