package handlers

import (
	"context"
	"strings"

	"fetchmoona/internal/bot/ctxkey"
	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	tele "gopkg.in/telebot.v4"
)

func LinkHandler(userSvc *services.UserService) tele.HandlerFunc {
	return func(c tele.Context) error {
		lang := i18n.DetectLang(c.Sender())
		user, ok := ctxkey.UserFromCtx(c)
		if !ok {
			return nil
		}

		parts := strings.Fields(c.Text())
		if len(parts) < 2 {
			return c.Send(i18n.T(lang, "link_format"))
		}

		token := strings.TrimSpace(parts[1])
		err := userSvc.LinkAccount(context.Background(), user.TelegramID, token)
		if err != nil {
			return c.Send(i18n.T(lang, "link_failed"))
		}

		return c.Send(i18n.T(lang, "link_success"))
	}
}
