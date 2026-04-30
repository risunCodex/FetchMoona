package handlers

import (
	"context"
	"fmt"

	"fetchmoona/internal/bot/ctxkey"
	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func ReferHandler(userSvc *services.UserService, refSvc *services.ReferralService) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		lang := i18n.DetectLang(update.Message.From)
		user, ok := ctxkey.UserFromCtx(ctx)
		if !ok {
			return
		}

		code, err := refSvc.GetOrCreateCode(ctx, user.ID)
		if err != nil {
			b.SendMessage(ctx, &bot.SendMessageParams{
				ChatID: update.Message.Chat.ID,
				Text:   i18n.T(lang, "referral_failed"),
			})
			return
		}

		stats, _ := refSvc.GetStats(ctx, user.ID)

		me, _ := b.GetMe(ctx)
		botUsername := "downaria_bot"
		if me != nil {
			botUsername = me.Username
		}

		referralLink := fmt.Sprintf("https://t.me/%s?start=%s", botUsername, code)

		msg := fmt.Sprintf("%s\n\n%s\n%s\n\n%s\n%s\n%s\n\n%s\n%s\n%s\n%s\n\n%s",
			i18n.T(lang, "referral_title"),
			i18n.T(lang, "referral_code", code),
			i18n.T(lang, "referral_link", referralLink),
			i18n.T(lang, "referral_stats"),
			i18n.T(lang, "referral_used", stats.CurrentUses),
			i18n.T(lang, "referral_limit", stats.MaxUses),
			i18n.T(lang, "referral_rewards"),
			i18n.T(lang, "referral_reward1"),
			i18n.T(lang, "referral_reward2"),
			i18n.T(lang, "referral_reward3"),
			i18n.T(lang, "referral_share"),
		)

		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: update.Message.Chat.ID,
			Text:   msg,
		})
	}
}
