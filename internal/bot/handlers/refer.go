package handlers

import (
	"context"
	"fmt"

	"fetchmoona/internal/bot/config"
	"fetchmoona/internal/bot/ctxkey"
	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	tele "gopkg.in/telebot.v4"
)

func ReferHandler(cfg *config.Config, userSvc *services.UserService, refSvc *services.ReferralService) tele.HandlerFunc {
	return func(c tele.Context) error {
		lang := i18n.DetectLang(c.Sender())
		user, ok := ctxkey.UserFromCtx(c)
		if !ok {
			return nil
		}

		code, err := refSvc.GetOrCreateCode(context.Background(), user.ID)
		if err != nil {
			return c.Send(i18n.T(lang, "referral_failed"))
		}

		stats, _ := refSvc.GetStats(context.Background(), user.ID)

		botUsername := cfg.BotUsername
		if botUsername == "" {
			botUsername = "downaria_bot"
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

		return c.Send(msg)
	}
}
