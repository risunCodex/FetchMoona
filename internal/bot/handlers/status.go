package handlers

import (
	"context"
	"fmt"

	"fetchmoona/internal/bot/ctxkey"
	"fetchmoona/internal/bot/i18n"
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
		total, _, _ := userSvc.GetStats(context.Background(), user.ID)

		plan := i18n.T(lang, "plan_free")
		limit := i18n.T(lang, "limit_free")
		if userSvc.IsVIP(user) {
			if user.Plan == "vip" {
				plan = i18n.T(lang, "plan_vip")
				limit = i18n.T(lang, "limit_vip")
			} else {
				plan = i18n.T(lang, "plan_premium")
				limit = i18n.T(lang, "limit_premium")
			}
			if user.PlanExpiresAt != nil {
				plan += "\n" + i18n.T(lang, "expires_at", user.PlanExpiresAt.Format("02 Jan 2006"))
			}
		}

		msg := fmt.Sprintf("%s\n\n%s\n%s\n\n%s\n%s\n%s",
			i18n.T(lang, "status_title"),
			i18n.T(lang, "status_plan", plan),
			i18n.T(lang, "status_limit", limit),
			i18n.T(lang, "status_stats"),
			i18n.T(lang, "status_total", total),
			i18n.T(lang, "status_member", user.CreatedAt.Format("02 Jan 2006")),
		)

		return c.Send(msg)
	}
}
