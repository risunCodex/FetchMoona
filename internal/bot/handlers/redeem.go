package handlers

import (
	"context"
	"errors"
	"strings"

	"fetchmoona/internal/bot/ctxkey"
	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	tele "gopkg.in/telebot.v4"
)

func RedeemHandler(userSvc *services.UserService, refSvc *services.ReferralService) tele.HandlerFunc {
	return func(c tele.Context) error {
		lang := i18n.DetectLang(c.Sender())
		user, ok := ctxkey.UserFromCtx(c)
		if !ok {
			return nil
		}

		parts := strings.Fields(c.Text())
		if len(parts) < 2 {
			return c.Send(i18n.T(lang, "redeem_format"))
		}

		code := parts[1]

		err := refSvc.Redeem(context.Background(), user.ID, code)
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
			return c.Send(text)
		}

		return c.Send(i18n.T(lang, "redeem_success"))
	}
}
