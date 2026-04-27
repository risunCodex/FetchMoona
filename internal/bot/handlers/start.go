package handlers

import (
	"context"
	"fmt"

	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func StartHandler(userSvc *services.UserService, refSvc *services.ReferralService) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		lang := i18n.DetectLang(update.Message.From)
		user, _ := userSvc.GetOrCreate(ctx, update.Message.From.ID, update.Message.From.Username)

		// Check for referral code in /start command
		if len(update.Message.Text) > 7 {
			code := update.Message.Text[7:]
			if code != "" {
				err := refSvc.Redeem(ctx, user.ID, code)
				if err == nil {
					b.SendMessage(ctx, &bot.SendMessageParams{
						ChatID: update.Message.Chat.ID,
						Text:   i18n.T(lang, "redeem_success"),
					})
				}
			}
		}

		tier := i18n.T(lang, "tier_free")
		if userSvc.IsVIP(user) {
			if user.Tier == "premium_plus" {
				tier = i18n.T(lang, "tier_premium_plus")
			} else {
				tier = i18n.T(lang, "tier_premium")
			}
		}

		msg := fmt.Sprintf("%s\n\n%s\n\n%s\n\n%s",
			i18n.T(lang, "welcome"),
			i18n.T(lang, "status_account", tier),
			i18n.T(lang, "send_url"),
			i18n.T(lang, "use_help"),
		)

		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: update.Message.Chat.ID,
			Text:   msg,
		})
	}
}
