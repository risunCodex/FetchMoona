package middleware

import (
	"context"
	"log/slog"

	botconfig "fetchmoona/internal/bot/config"
	"fetchmoona/internal/bot/ctxkey"
	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"
	"fetchmoona/internal/availability"

	tele "gopkg.in/telebot.v4"
)

type Auth struct {
	cfg      *botconfig.Config
	userSvc  *services.UserService
	rateSvc  *services.RateLimitService
	availSvc availability.ServiceReader
}

func NewAuth(cfg *botconfig.Config, userSvc *services.UserService) *Auth {
	return &Auth{cfg: cfg, userSvc: userSvc}
}

func (a *Auth) WithRateLimit(rateSvc *services.RateLimitService) *Auth {
	a.rateSvc = rateSvc
	return a
}

func (a *Auth) WithAvailability(svc availability.ServiceReader) *Auth {
	a.availSvc = svc
	return a
}

func (a *Auth) Wrap(handler tele.HandlerFunc) tele.HandlerFunc {
	return func(c tele.Context) error {
		var telegramID int64
		var username string
		var chatID int64
		var lang i18n.Lang

		if sender := c.Sender(); sender != nil {
			telegramID = sender.ID
			username = sender.Username
			lang = i18n.DetectLang(sender)
		}
		if chat := c.Chat(); chat != nil {
			chatID = chat.ID
		} else {
			return handler(c)
		}

		isAdminUser := a.cfg != nil && a.cfg.IsAdmin(telegramID, username)
		if !isAdminUser && a.availSvc != nil {
			state := a.availSvc.Current(context.Background())
			if state.Mode == availability.ModeMaintenance {
				_, _ = c.Bot().Send(&tele.Chat{ID: chatID}, i18n.T(lang, "maintenance_mode"))
				return nil
			}
		}

		user, err := a.userSvc.GetOrCreate(context.Background(), telegramID, username)
		if err != nil {
			slog.Error("bot_auth_get_or_create_failed", "telegram_id", telegramID, "username", username, "error", err)
			_, err = c.Bot().Send(&tele.Chat{ID: chatID}, i18n.T(lang, "error_generic"))
			return err
		}

		if isAdminUser {
			if err := a.userSvc.EnsureAdminProfile(context.Background(), telegramID); err != nil {
				slog.Error("bot_auth_ensure_admin_failed", "telegram_id", telegramID, "username", username, "error", err)
			} else {
				user.Plan = "vip"
				user.PlanExpiresAt = nil
				user.IsBanned = false
			}
		}

		if user.IsBanned {
			_, err = c.Bot().Send(&tele.Chat{ID: chatID}, i18n.T(lang, "error_banned"))
			return err
		}

		ctxkey.WithUser(c, user)

		return handler(c)
	}
}
