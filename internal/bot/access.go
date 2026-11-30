package bot

import tele "gopkg.in/telebot.v3"

// Workouts and reports are personal even when the bot is added to a group.
func privateChat(next tele.HandlerFunc) tele.HandlerFunc {
	return func(c tele.Context) error {
		user, chat := c.Sender(), c.Chat()
		if user == nil || chat == nil || chat.Type != tele.ChatPrivate || user.ID <= 0 || chat.ID != user.ID {
			return nil
		}
		return next(c)
	}
}

func (b *Bot) ownerOnly(next tele.HandlerFunc) tele.HandlerFunc {
	return func(c tele.Context) error {
		if c.Sender().ID != b.ownerID {
			const message = "Этот раздел доступен только владельцу."
			if c.Callback() != nil {
				return c.Respond(&tele.CallbackResponse{Text: message})
			}
			return c.Send(message, mainMenu(false))
		}
		return next(c)
	}
}
