package middleware

import (
	"context"

	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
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

func (a *Auth) Wrap(handler bot.HandlerFunc) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		var telegramID int64
		var username string
		var chatID int64
		var lang i18n.Lang

		if update.Message != nil {
			telegramID = update.Message.From.ID
			username = update.Message.From.Username
			chatID = update.Message.Chat.ID
			lang = i18n.DetectLang(update.Message.From)
		} else if update.CallbackQuery != nil {
			telegramID = update.CallbackQuery.From.ID
			username = update.CallbackQuery.From.Username
			chatID = update.CallbackQuery.Message.Message.Chat.ID
			lang = i18n.DetectLang(&update.CallbackQuery.From)
		} else {
			handler(ctx, b, update)
			return
		}

		user, err := a.userSvc.GetOrCreate(ctx, telegramID, username)
		if err != nil {
			b.SendMessage(ctx, &bot.SendMessageParams{
				ChatID: chatID,
				Text:   i18n.T(lang, "error_generic"),
			})
			return
		}

		// Check if user is banned
		if user.BotBlocked {
			b.SendMessage(ctx, &bot.SendMessageParams{
				ChatID: chatID,
				Text:   i18n.T(lang, "error_banned"),
			})
			return
		}

		// Store user in context for handlers
		ctx = context.WithValue(ctx, "user", user)

		handler(ctx, b, update)
	}
}
