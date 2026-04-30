package handlers

import (
	"context"
	"fmt"
	"time"

	"fetchmoona/internal/bot/ctxkey"
	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	tele "gopkg.in/telebot.v4"
)

type HistoryEntry struct {
	Platform  string    `db:"platform"`
	URL       string    `db:"url"`
	Status    string    `db:"status"`
	CreatedAt time.Time `db:"created_at"`
}

func HistoryHandler(userSvc *services.UserService) tele.HandlerFunc {
	return func(c tele.Context) error {
		lang := i18n.DetectLang(c.Sender())
		user, ok := ctxkey.UserFromCtx(c)
		if !ok {
			return nil
		}

		rows, err := userSvc.Query(context.Background(), `
			SELECT platform, metadata->>'url' as url, status, created_at 
			FROM public.events 
			WHERE user_id = $1 AND event_type = 'download'
			ORDER BY created_at DESC 
			LIMIT 10
		`, user.ID)

		var history []HistoryEntry
		if err == nil {
			if pgRows, ok := rows.(interface {
				Next() bool
				Scan(...interface{}) error
				Close()
			}); ok {
				defer pgRows.Close()
				for pgRows.Next() {
					var h HistoryEntry
					if err := pgRows.Scan(&h.Platform, &h.URL, &h.Status, &h.CreatedAt); err == nil {
						history = append(history, h)
					}
				}
			}
		}

		msg := i18n.T(lang, "history_title") + "\n\n"

		if len(history) == 0 {
			msg += i18n.T(lang, "history_empty")
		} else {
			for i, h := range history {
				status := "✅"
				if h.Status != "success" {
					status = "❌"
				}
				msg += fmt.Sprintf("%d. %s %s\n   %s\n   %s\n\n",
					i+1, status, h.Platform,
					truncate(h.URL, 50),
					h.CreatedAt.Format("02 Jan 15:04"))
			}
		}

		return c.Send(msg)
	}
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
