package handlers

import (
	"context"

	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func InlineHandler(dlSvc *services.DownloadService) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		if update.InlineQuery == nil {
			return
		}

		lang := i18n.DetectLang(update.InlineQuery.From)
		query := update.InlineQuery.Query

		if query == "" {
			b.AnswerInlineQuery(ctx, &bot.AnswerInlineQueryParams{
				InlineQueryID: update.InlineQuery.ID,
				Results: []models.InlineQueryResult{
					&models.InlineQueryResultArticle{
						ID:    "help",
						Title: i18n.T(lang, "inline_help_title"),
						InputMessageContent: models.InputTextMessageContent{
							MessageText: i18n.T(lang, "inline_help_text"),
						},
					},
				},
			})
			return
		}

		media, err := dlSvc.Extract(ctx, query)
		if err != nil {
			b.AnswerInlineQuery(ctx, &bot.AnswerInlineQueryParams{
				InlineQueryID: update.InlineQuery.ID,
				Results: []models.InlineQueryResult{
					&models.InlineQueryResultArticle{
						ID:    "error",
						Title: i18n.T(lang, "inline_error"),
						InputMessageContent: models.InputTextMessageContent{
							MessageText: i18n.T(lang, "inline_error_detail", err.Error()),
						},
					},
				},
			})
			return
		}

		b.AnswerInlineQuery(ctx, &bot.AnswerInlineQueryParams{
			InlineQueryID: update.InlineQuery.ID,
			Results: []models.InlineQueryResult{
				&models.InlineQueryResultArticle{
					ID:          "download",
					Title:       i18n.T(lang, "btn_download_quality", media.Title),
					Description: i18n.T(lang, "btn_platform", media.Platform),
					InputMessageContent: models.InputTextMessageContent{
						MessageText: query,
					},
				},
			},
		})
	}
}
