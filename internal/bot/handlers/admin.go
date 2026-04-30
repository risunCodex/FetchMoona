package handlers

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fetchmoona/internal/bot/config"
	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/models"
	"fetchmoona/internal/bot/services"

	tele "gopkg.in/telebot.v4"
)

func isAdminUser(cfg *config.Config, user *tele.User) bool {
	if user == nil {
		return false
	}
	return cfg.IsAdmin(user.ID, user.Username)
}

func StatsHandler(cfg *config.Config, statsSvc *services.StatsService) tele.HandlerFunc {
	return func(c tele.Context) error {
		lang := i18n.DetectLang(c.Sender())

		if !isAdminUser(cfg, c.Sender()) {
			return c.Send(i18n.T(lang, "admin_only"))
		}

		stats, err := statsSvc.GetGlobal(context.Background())
		if err != nil {
			return c.Send(i18n.T(lang, "stats_failed"))
		}

		msg := fmt.Sprintf("%s\n\n%s\n%s\n%s\n%s\n\n%s\n%s\n%s",
			i18n.T(lang, "stats_title"),
			i18n.T(lang, "stats_users", stats.TotalUsers),
			i18n.T(lang, "stats_premium", stats.VIPUsers),
			i18n.T(lang, "stats_downloads", stats.TotalDownloads),
			i18n.T(lang, "stats_success", stats.SuccessRate),
			i18n.T(lang, "stats_today"),
			i18n.T(lang, "stats_today_dl", stats.TodayDownloads),
			i18n.T(lang, "stats_today_users", stats.TodayUsers),
		)

		return c.Send(msg)
	}
}

func VIPHandler(cfg *config.Config, userSvc *services.UserService) tele.HandlerFunc {
	return func(c tele.Context) error {
		lang := i18n.DetectLang(c.Sender())

		if !isAdminUser(cfg, c.Sender()) {
			return nil
		}

		parts := strings.Fields(c.Text())
		if len(parts) < 3 {
			return c.Send(i18n.T(lang, "vip_format"))
		}

		targetID, _ := strconv.ParseInt(parts[1], 10, 64)
		days, _ := strconv.Atoi(parts[2])

		expiresAt := time.Now().Add(time.Duration(days) * 24 * time.Hour)

		_, err := userSvc.Exec(context.Background(), `
			UPDATE public.users 
			SET tier = $1, tier_expires_at = $2 
			WHERE telegram_id = $3
		`, models.TierPremium, expiresAt, targetID)

		if err != nil {
			return c.Send(i18n.T(lang, "vip_failed"))
		}

		return c.Send(i18n.T(lang, "vip_success", targetID, days))
	}
}

func BanHandler(cfg *config.Config, userSvc *services.UserService) tele.HandlerFunc {
	return func(c tele.Context) error {
		lang := i18n.DetectLang(c.Sender())

		if !isAdminUser(cfg, c.Sender()) {
			return nil
		}

		parts := strings.Fields(c.Text())
		if len(parts) < 2 {
			return c.Send(i18n.T(lang, "ban_format"))
		}

		targetID, _ := strconv.ParseInt(parts[1], 10, 64)

		_, err := userSvc.Exec(context.Background(), `
			UPDATE public.users 
			SET bot_blocked = true 
			WHERE telegram_id = $1
		`, targetID)

		if err != nil {
			return c.Send(i18n.T(lang, "ban_failed"))
		}

		return c.Send(i18n.T(lang, "ban_success", targetID))
	}
}

func BroadcastHandler(cfg *config.Config, userSvc *services.UserService) tele.HandlerFunc {
	return func(c tele.Context) error {
		lang := i18n.DetectLang(c.Sender())

		if !isAdminUser(cfg, c.Sender()) {
			return nil
		}

		text := strings.TrimPrefix(c.Text(), "/broadcast ")
		if text == c.Text() {
			return c.Send(i18n.T(lang, "broadcast_format"))
		}

		statusMsg, err := c.Bot().Send(c.Chat(), i18n.T(lang, "broadcast_start"))
		if err != nil {
			return err
		}

		rows, err := userSvc.Query(context.Background(), `SELECT telegram_id FROM public.users WHERE bot_blocked = false AND telegram_id IS NOT NULL`)
		if err != nil {
			_, _ = c.Bot().Edit(statusMsg, i18n.T(lang, "broadcast_failed"))
			return nil
		}

		sent := 0
		failed := 0

		if pgRows, ok := rows.(interface {
			Next() bool
			Scan(...interface{}) error
			Close()
		}); ok {
			defer pgRows.Close()
			for pgRows.Next() {
				var telegramID int64
				if err := pgRows.Scan(&telegramID); err != nil {
					failed++
					continue
				}

				_, err := c.Bot().Send(&tele.Chat{ID: telegramID}, text)
				if err != nil {
					failed++
				} else {
					sent++
				}
			}
		}

		_, err = c.Bot().Edit(statusMsg, i18n.T(lang, "broadcast_done", sent, failed))
		return err
	}
}
