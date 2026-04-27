package handlers

import (
	"context"

	"fetchmoona/internal/bot/i18n"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func DefaultHandler(ctx context.Context, b *bot.Bot, update *models.Update) {
	if update.Message == nil {
		return
	}

	lang := i18n.DetectLang(update.Message.From)
	b.SendMessage(ctx, &bot.SendMessageParams{
		ChatID: update.Message.Chat.ID,
		Text:   i18n.T(lang, "default_wip"),
	})
}
