package handlers

import (
	"context"
	"strings"

	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func RedeemHandler(userSvc *services.UserService, refSvc *services.ReferralService) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		lang := i18n.DetectLang(update.Message.From)
		user, _ := userSvc.GetOrCreate(ctx, update.Message.From.ID, update.Message.From.Username)

		parts := strings.Fields(update.Message.Text)
		if len(parts) < 2 {
			b.SendMessage(ctx, &bot.SendMessageParams{
				ChatID: update.Message.Chat.ID,
				Text:   i18n.T(lang, "redeem_format"),
			})
			return
		}

		code := parts[1]

		err := refSvc.Redeem(ctx, user.ID, code)
		if err != nil {
			b.SendMessage(ctx, &bot.SendMessageParams{
				ChatID: update.Message.Chat.ID,
				Text:   i18n.T(lang, "redeem_failed", err.Error()),
			})
			return
		}

		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: update.Message.Chat.ID,
			Text:   i18n.T(lang, "redeem_success"),
		})
	}
}
