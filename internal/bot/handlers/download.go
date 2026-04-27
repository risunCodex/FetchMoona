package handlers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"time"

	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

var urlRegex = regexp.MustCompile(`https?://[^\s]+`)

func DownloadHandler(userSvc *services.UserService, dlSvc *services.DownloadService, rateSvc *services.RateLimitService) bot.HandlerFunc {
	return func(ctx context.Context, b *bot.Bot, update *models.Update) {
		if update.Message == nil || update.Message.Text == "" {
			return
		}

		url := urlRegex.FindString(update.Message.Text)
		if url == "" {
			return
		}

		lang := i18n.DetectLang(update.Message.From)
		user, _ := userSvc.GetOrCreate(ctx, update.Message.From.ID, update.Message.From.Username)

		// Rate limit check
		allowed, _, err := rateSvc.Check(ctx, user.TelegramID, user.Tier)
		if err == nil && !allowed {
			b.SendMessage(ctx, &bot.SendMessageParams{
				ChatID: update.Message.Chat.ID,
				Text:   i18n.T(lang, "limit_reached"),
			})
			return
		}

		// Send processing message
		msg, _ := b.SendMessage(ctx, &bot.SendMessageParams{
			ChatID: update.Message.Chat.ID,
			Text:   i18n.T(lang, "extracting"),
		})

		// Add timeout for extraction
		extractCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()

		// Extract metadata
		media, err := dlSvc.Extract(extractCtx, url)
		if err != nil {
			b.EditMessageText(ctx, &bot.EditMessageTextParams{
				ChatID:    update.Message.Chat.ID,
				MessageID: msg.ID,
				Text:      i18n.T(lang, "download_failed", err.Error()),
			})
			dlSvc.RecordDownload(ctx, userSvc, user.ID, "unknown", url, false)
			return
		}

		// Check if formats available
		if len(media.Formats) == 0 {
			b.EditMessageText(ctx, &bot.EditMessageTextParams{
				ChatID:    update.Message.Chat.ID,
				MessageID: msg.ID,
				Text:      i18n.T(lang, "no_formats"),
			})
			dlSvc.RecordDownload(ctx, userSvc, user.ID, media.Platform, url, false)
			return
		}

		// Build inline keyboard with quality options
		var buttons [][]models.InlineKeyboardButton
		for _, format := range media.Formats {
			token := newCallbackToken()
			if err := userSvc.SaveDownloadChoice(ctx, user.TelegramID, token, url, format.Quality, 30*time.Minute); err != nil {
				continue
			}
			data, _ := json.Marshal(map[string]string{
				"a": "dl",
				"t": token,
			})
			buttons = append(buttons, []models.InlineKeyboardButton{
				{Text: i18n.T(lang, "btn_download_quality", format.Quality), CallbackData: string(data)},
			})
		}

		// Show media info with quality buttons
		b.EditMessageText(ctx, &bot.EditMessageTextParams{
			ChatID:    update.Message.Chat.ID,
			MessageID: msg.ID,
			Text:      i18n.T(lang, "select_quality", media.Title, media.Platform),
			ReplyMarkup: &models.InlineKeyboardMarkup{
				InlineKeyboard: buttons,
			},
		})
	}
}

func newCallbackToken() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return time.Now().Format("150405.000000000")
	}
	return hex.EncodeToString(b[:])
}
