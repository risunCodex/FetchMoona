package handlers

import (
	"context"
	"fmt"

	"fetchmoona/internal/bot/ctxkey"
	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/models"
	"fetchmoona/internal/bot/services"

	tele "gopkg.in/telebot.v4"
)

func StatusHandler(userSvc *services.UserService) tele.HandlerFunc {
	return func(c tele.Context) error {
		lang := i18n.DetectLang(c.Sender())
		user, ok := ctxkey.UserFromCtx(c)
		if !ok {
			return nil
		}
		total, today, _ := userSvc.GetStats(context.Background(), user.ID)

		tier := i18n.T(lang, "tier_free")
		limit := i18n.T(lang, "limit_free")
		if userSvc.IsVIP(user) {
			if user.Tier == models.TierPremiumPlus {
				tier = i18n.T(lang, "tier_premium_plus")
				limit = i18n.T(lang, "limit_premium_plus")
			} else {
				tier = i18n.T(lang, "tier_premium")
				limit = i18n.T(lang, "limit_premium")
			}
			if user.TierExpiresAt != nil {
				tier += "\n" + i18n.T(lang, "expires_at", user.TierExpiresAt.Format("02 Jan 2006"))
			}
		}

		msg := fmt.Sprintf("%s\n\n%s\n%s\n\n%s\n%s\n%s\n%s",
			i18n.T(lang, "status_title"),
			i18n.T(lang, "status_tier", tier),
			i18n.T(lang, "status_limit", limit),
			i18n.T(lang, "status_stats"),
			i18n.T(lang, "status_today", today),
			i18n.T(lang, "status_total", total),
			i18n.T(lang, "status_member", user.CreatedAt.Format("02 Jan 2006")),
		)

		return c.Send(msg)
	}
}
