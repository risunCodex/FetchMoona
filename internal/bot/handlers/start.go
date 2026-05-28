package handlers

import (
	"fmt"

	"fetchmoona/internal/bot/models"
	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	tele "gopkg.in/telebot.v4"
)

func StartHandler(userSvc *services.UserService) tele.HandlerFunc {
	return func(c tele.Context) error {
		lang := i18n.DetectLang(c.Sender())
		user, ok := models.UserFromCtx(c)
		if !ok {
			return nil
		}

		plan := i18n.T(lang, "plan_free")
		if userSvc.IsVIP(user) {
			if user.Plan == "vip" {
				plan = i18n.T(lang, "plan_vip")
			} else {
				plan = i18n.T(lang, "plan_premium")
			}
		}

		msg := fmt.Sprintf("%s\n\n%s\n\n%s\n\n%s",
			i18n.T(lang, "welcome"),
			i18n.T(lang, "status_account", plan),
			i18n.T(lang, "send_url"),
			i18n.T(lang, "use_help"),
		)

		return c.Send(msg)
	}
}
