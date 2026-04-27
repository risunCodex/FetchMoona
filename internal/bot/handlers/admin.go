package handlers

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fetchmoona/internal/bot/config"
	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func isAdminUser(cfg *config.Config, user *models.User) bool {
	if user == nil {
		return false
	}
	return cfg.IsAdmin(user.ID, user.Username)
}

func StatsHandler(cfg *config.Config, statsSvc *services.StatsService) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		lang := i18n.DetectLang(update.Message.From)

		if !isAdminUser(cfg, update.Message.From) {
			b.SendMessage(ctx, &bot.SendMessageParams{
				ChatID: update.Message.Chat.ID,
				Text:   i18n.T(lang, "admin_only"),
			})
			return
		}

		stats, err := statsSvc.GetGlobal(ctx)
		if err != nil {
			b.SendMessage(ctx, &bot.SendMessageParams{
				ChatID: update.Message.Chat.ID,
				Text:   i18n.T(lang, "stats_failed"),
			})
			return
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

		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: update.Message.Chat.ID,
			Text:   msg,
		})
	}
}

func VIPHandler(cfg *config.Config, userSvc *services.UserService) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		lang := i18n.DetectLang(update.Message.From)

		if !isAdminUser(cfg, update.Message.From) {
			return
		}

		parts := strings.Fields(update.Message.Text)
		if len(parts) < 3 {
			b.SendMessage(ctx, &bot.SendMessageParams{
				ChatID: update.Message.Chat.ID,
				Text:   i18n.T(lang, "vip_format"),
			})
			return
		}

		targetID, _ := strconv.ParseInt(parts[1], 10, 64)
		days, _ := strconv.Atoi(parts[2])

		expiresAt := time.Now().Add(time.Duration(days) * 24 * time.Hour)

		_, err := userSvc.Exec(ctx, `
			UPDATE accounts.users 
			SET tier = 'premium', tier_expires_at = $1 
			WHERE telegram_id = $2
		`, expiresAt, targetID)

		if err != nil {
			b.SendMessage(ctx, &bot.SendMessageParams{
				ChatID: update.Message.Chat.ID,
				Text:   i18n.T(lang, "vip_failed"),
			})
			return
		}

		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: update.Message.Chat.ID,
			Text:   i18n.T(lang, "vip_success", targetID, days),
		})
	}
}

func BanHandler(cfg *config.Config, userSvc *services.UserService) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		lang := i18n.DetectLang(update.Message.From)

		if !isAdminUser(cfg, update.Message.From) {
			return
		}

		parts := strings.Fields(update.Message.Text)
		if len(parts) < 2 {
			b.SendMessage(ctx, &bot.SendMessageParams{
				ChatID: update.Message.Chat.ID,
				Text:   i18n.T(lang, "ban_format"),
			})
			return
		}

		targetID, _ := strconv.ParseInt(parts[1], 10, 64)

		_, err := userSvc.Exec(ctx, `
			UPDATE accounts.users 
			SET bot_blocked = true 
			WHERE telegram_id = $1
		`, targetID)

		if err != nil {
			b.SendMessage(ctx, &bot.SendMessageParams{
				ChatID: update.Message.Chat.ID,
				Text:   i18n.T(lang, "ban_failed"),
			})
			return
		}

		b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: update.Message.Chat.ID,
			Text:   i18n.T(lang, "ban_success", targetID),
		})
	}
}

func BroadcastHandler(cfg *config.Config, userSvc *services.UserService) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		lang := i18n.DetectLang(update.Message.From)

		if !isAdminUser(cfg, update.Message.From) {
			return
		}

		text := strings.TrimPrefix(update.Message.Text, "/broadcast ")
		if text == update.Message.Text {
			b.SendMessage(ctx, &bot.SendMessageParams{
				ChatID: update.Message.Chat.ID,
				Text:   i18n.T(lang, "broadcast_format"),
			})
			return
		}

		statusMsg, _ := b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: update.Message.Chat.ID,
			Text:   i18n.T(lang, "broadcast_start"),
		})

		rows, err := userSvc.Query(ctx, `SELECT telegram_id FROM accounts.users WHERE bot_blocked = false AND telegram_id IS NOT NULL`)
		if err != nil {
			b.EditMessageText(ctx, &bot.EditMessageTextParams{
				ChatID:    update.Message.Chat.ID,
				MessageID: statusMsg.ID,
				Text:      i18n.T(lang, "broadcast_failed"),
			})
			return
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

				_, err := b.SendMessage(ctx, &bot.SendMessageParams{
					ChatID: telegramID,
					Text:   text,
				})
				if err != nil {
					failed++
				} else {
					sent++
				}
			}
		}

		b.EditMessageText(ctx, &bot.EditMessageTextParams{
			ChatID:    update.Message.Chat.ID,
			MessageID: statusMsg.ID,
			Text:      i18n.T(lang, "broadcast_done", sent, failed),
		})
	}
}
