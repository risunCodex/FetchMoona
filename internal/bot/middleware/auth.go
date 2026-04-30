package middleware

import (
	"context"

	"fetchmoona/internal/bot/ctxkey"
	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	tele "gopkg.in/telebot.v4"
)

type Auth struct {
	userSvc *services.UserService
	rateSvc *services.RateLimitService
}

func NewAuth(userSvc *services.UserService) *Auth {
	return &Auth{userSvc: userSvc}
}

func (a *Auth) WithRateLimit(rateSvc *services.RateLimitService) *Auth {
	a.rateSvc = rateSvc
	return a
}

func (a *Auth) Wrap(handler tele.HandlerFunc) tele.HandlerFunc {
	return func(c tele.Context) error {
		var telegramID int64
		var username string
		var chatID int64
		var lang i18n.Lang

		if sender := c.Sender(); sender != nil {
			telegramID = sender.ID
			username = sender.Username
			lang = i18n.DetectLang(sender)
		}
		if chat := c.Chat(); chat != nil {
			chatID = chat.ID
		} else {
			return handler(c)
		}

		user, err := a.userSvc.GetOrCreate(context.Background(), telegramID, username)
		if err != nil {
			_, err = c.Bot().Send(&tele.Chat{ID: chatID}, i18n.T(lang, "error_generic"))
			return err
		}

		if user.BotBlocked {
			_, err = c.Bot().Send(&tele.Chat{ID: chatID}, i18n.T(lang, "error_banned"))
			return err
		}

		ctxkey.WithUser(c, user)

		return handler(c)
	}
}
