package handlers

import (
	"context"
	"fmt"
	"strings"

	"fetchmoona/internal/bot/ctxkey"
	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/models"
	"fetchmoona/internal/bot/services"

	tele "gopkg.in/telebot.v4"
)

func StartHandler(userSvc *services.UserService, refSvc *services.ReferralService) tele.HandlerFunc {
	return func(c tele.Context) error {
		lang := i18n.DetectLang(c.Sender())
		user, ok := ctxkey.UserFromCtx(c)
		if !ok {
			return nil
		}

		if message := c.Message(); message != nil {
			code := strings.TrimSpace(message.Payload)
			if code != "" {
				err := refSvc.Redeem(context.Background(), user.ID, code)
				if err == nil {
					_ = c.Send(i18n.T(lang, "redeem_success"))
				}
			}
		}

		tier := i18n.T(lang, "tier_free")
		if userSvc.IsVIP(user) {
			if user.Tier == models.TierPremiumPlus {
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

		return c.Send(msg)
	}
}
