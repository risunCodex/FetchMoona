package middleware

import (
	"context"
	"log"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func Logging(handler bot.HandlerFunc) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		start := time.Now()

		var userID int64
		var username string
		var msgType string

		if update.Message != nil {
			userID = update.Message.From.ID
			username = update.Message.From.Username
			msgType = "message"
		} else if update.CallbackQuery != nil {
			userID = update.CallbackQuery.From.ID
			username = update.CallbackQuery.From.Username
			msgType = "callback"
		} else if update.InlineQuery != nil {
			userID = update.InlineQuery.From.ID
			username = update.InlineQuery.From.Username
			msgType = "inline"
		}

		handler(ctx, b, update)

		log.Printf("[%s] user=%d username=%s duration=%v", msgType, userID, username, time.Since(start))
	}
}
