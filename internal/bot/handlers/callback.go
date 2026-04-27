package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

type CallbackData struct {
	Action  string `json:"a"`
	Token   string `json:"t"`
	URL     string `json:"u"`
	Quality string `json:"q"`
}

func CallbackHandler(userSvc *services.UserService, dlSvc *services.DownloadService, rateSvc *services.RateLimitService) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		if update.CallbackQuery == nil {
			return
		}

		lang := i18n.DetectLang(&update.CallbackQuery.From)

		var data CallbackData
		if err := json.Unmarshal([]byte(update.CallbackQuery.Data), &data); err != nil {
			b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{
				CallbackQueryID: update.CallbackQuery.ID,
				Text:            i18n.T(lang, "error_generic"),
			})
			return
		}

		user, _ := userSvc.GetOrCreate(ctx, update.CallbackQuery.From.ID, update.CallbackQuery.From.Username)
		if data.Token != "" {
			choice, err := userSvc.GetDownloadChoice(ctx, user.TelegramID, data.Token)
			if err != nil {
				b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{
					CallbackQueryID: update.CallbackQuery.ID,
					Text:            i18n.T(lang, "error_generic"),
					ShowAlert:       true,
				})
				return
			}
			data.URL = choice.URL
			data.Quality = choice.Quality
		}

		// Check rate limit
		allowed, _, err := rateSvc.Check(ctx, user.TelegramID, user.Tier)
		if err == nil && !allowed {
			b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{
				CallbackQueryID: update.CallbackQuery.ID,
				Text:            i18n.T(lang, "limit_reached"),
				ShowAlert:       true,
			})
			return
		}

		b.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID,
			Text:            i18n.T(lang, "processing"),
		})

		b.EditMessageText(ctx, &bot.EditMessageTextParams{
			ChatID:    update.CallbackQuery.Message.Message.Chat.ID,
			MessageID: update.CallbackQuery.Message.Message.ID,
			Text:      i18n.T(lang, "downloading", data.Quality),
		})

		downloadCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()

		media, err := dlSvc.Extract(downloadCtx, data.URL)
		if err != nil {
			b.EditMessageText(ctx, &bot.EditMessageTextParams{
				ChatID:    update.CallbackQuery.Message.Message.Chat.ID,
				MessageID: update.CallbackQuery.Message.Message.ID,
				Text:      i18n.T(lang, "download_failed", err.Error()),
			})
			return
		}

		var downloadURL string
		var fileSize int64
		for _, f := range media.Formats {
			if f.Quality == data.Quality {
				downloadURL = f.URL
				fileSize = f.Size
				break
			}
		}

		if downloadURL == "" && len(media.Formats) > 0 {
			downloadURL = media.Formats[0].URL
			fileSize = media.Formats[0].Size
		}

		reader, _, err := dlSvc.Download(downloadCtx, downloadURL)
		if err != nil {
			b.EditMessageText(ctx, &bot.EditMessageTextParams{
				ChatID:    update.CallbackQuery.Message.Message.Chat.ID,
				MessageID: update.CallbackQuery.Message.Message.ID,
				Text:      i18n.T(lang, "download_failed", err.Error()),
			})
			dlSvc.RecordDownload(ctx, userSvc, user.ID, media.Platform, data.URL, false)
			return
		}
		defer reader.Close()

		caption := i18n.T(lang, "download_success", media.Title, data.Quality)

		var sendErr error
		if fileSize > 50*1024*1024 {
			_, sendErr = b.SendDocument(ctx, &bot.SendDocumentParams{
				ChatID:   update.CallbackQuery.Message.Message.Chat.ID,
				Document: &models.InputFileUpload{Filename: media.Title + ".mp4", Data: reader},
				Caption:  caption,
			})
		} else {
			_, sendErr = b.SendVideo(ctx, &bot.SendVideoParams{
				ChatID:  update.CallbackQuery.Message.Message.Chat.ID,
				Video:   &models.InputFileUpload{Filename: media.Title + ".mp4", Data: reader},
				Caption: caption,
			})
		}

		success := sendErr == nil
		dlSvc.RecordDownload(ctx, userSvc, user.ID, media.Platform, data.URL, success)

		b.DeleteMessage(ctx, &bot.DeleteMessageParams{
			ChatID:    update.CallbackQuery.Message.Message.Chat.ID,
			MessageID: update.CallbackQuery.Message.Message.ID,
		})

		if !success {
			b.SendMessage(ctx, &bot.SendMessageParams{
				ChatID: update.CallbackQuery.Message.Message.Chat.ID,
				Text:   i18n.T(lang, "send_file_failed"),
			})
		}
	}
}

// formatSize formats bytes to human-readable string
func formatSize(bytes int64) string {
	if bytes < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(bytes)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(bytes)/(1024*1024))
}
