package handlers

import (
	"context"
	"errors"
	"strings"

	"fetchmoona/internal/bot/ctxkey"
	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func RedeemHandler(userSvc *services.UserService, refSvc *services.ReferralService) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		lang := i18n.DetectLang(update.Message.From)
		user, ok := ctxkey.UserFromCtx(ctx)
		if !ok {
			return
		}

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
			var text string
			switch {
			case errors.Is(err, services.ErrCodeInvalid):
				text = i18n.T(lang, "referral_code_invalid")
			case errors.Is(err, services.ErrCodeExhausted):
				text = i18n.T(lang, "referral_code_exhausted")
			case errors.Is(err, services.ErrAlreadyRedeemed):
				text = i18n.T(lang, "referral_already_used")
			default:
				text = i18n.T(lang, "error_generic")
			}
			b.SendMessage(ctx, &bot.SendMessageParams{
				ChatID: update.Message.Chat.ID,
				Text:   text,
			})
			return
		}

		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: update.Message.Chat.ID,
			Text:   i18n.T(lang, "redeem_success"),
		})
	}
}
