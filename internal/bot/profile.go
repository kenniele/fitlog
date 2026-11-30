package bot

import (
	"context"
	"fmt"
	"strings"
	"time"

	tele "gopkg.in/telebot.v3"
)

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
	return c.Send(text, mainMenu(user.ID == b.ownerID))
}
