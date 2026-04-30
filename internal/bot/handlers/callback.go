package handlers

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	tele "gopkg.in/telebot.v4"
)

type CallbackData struct {
	Token     string
	URL       string
	Quality   string
	DirectURL string
}

func CallbackHandler(userSvc *services.UserService, dlSvc *services.DownloadService, rateSvc *services.RateLimitService) tele.HandlerFunc {
	return func(c tele.Context) error {
		if c.Callback() == nil {
			return nil
		}

		lang := i18n.DetectLang(c.Sender())
		action, payload := resolveCallbackAction(c)

		switch action {
		case "menu_help":
			return HelpHandler(c)
		case "menu_status":
			return StatusHandler(userSvc)(c)
		}

		if action != "download_quality" {
			return nil
		}
		data := CallbackData{Token: payload}

		user, _ := userSvc.GetOrCreate(context.Background(), c.Sender().ID, c.Sender().Username)
		if services.IsTelegramServiceBlocked(context.Background(), userSvc.DB()) {
			return c.Respond(&tele.CallbackResponse{Text: "Telegram service is in maintenance mode.", ShowAlert: true})
		}
		if data.Token != "" {
			choice, err := userSvc.GetDownloadChoice(context.Background(), user.TelegramID, data.Token)
			if err != nil {
				return c.Respond(&tele.CallbackResponse{Text: i18n.T(lang, "error_generic"), ShowAlert: true})
			}
			data.URL = choice.URL
			data.Quality = choice.Quality
			if strings.TrimSpace(choice.DirectURL) != "" {
				data.DirectURL = choice.DirectURL
			}
		}

		allowed, _, err := rateSvc.Check(context.Background(), user.TelegramID, user.Tier)
		if err == nil && !allowed {
			return c.Respond(&tele.CallbackResponse{Text: i18n.T(lang, "limit_reached"), ShowAlert: true})
		}
		if strings.EqualFold(user.Tier, "free") {
			if wait := rateSvc.FreeWaitDuration(); wait > 0 {
				time.Sleep(wait)
			}
		}

		if err := c.Respond(&tele.CallbackResponse{Text: i18n.T(lang, "processing")}); err != nil {
			return err
		}
		qualityLabel := data.Quality
		if strings.TrimSpace(qualityLabel) == "" {
			qualityLabel = "default"
		}
		progressMsg, err := c.Bot().Send(c.Chat(), progressText(i18n.T(lang, "sending_quality", qualityLabel), 3, 8))
		if err != nil {
			return err
		}
		defer func() { _ = c.Bot().Delete(progressMsg) }()

		extractCtx, extractCancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer extractCancel()

		media, err := dlSvc.Extract(extractCtx, data.URL)
		if err != nil {
			_, _ = c.Bot().Edit(progressMsg, i18n.T(lang, "download_failed", err.Error()))
			return nil
		}
		if !dlSvc.SupportsTelegramDirect(media) {
			fallbackURL := dlSvc.BuildDownAriaFallbackURL(data.URL)
			_ = sendOversizeFallbackCard(c, media, buildOversizeMarkup(lang, fallbackURL, data.URL))
			_ = c.Delete()
			_ = dlSvc.RecordDownload(context.Background(), userSvc, user.ID, media.Platform, data.URL, 0, false, map[string]any{
				"telegram_id": user.TelegramID,
				"tier":        user.Tier,
				"quality":     data.Quality,
			})
			return nil
		}
		prepareCtx, prepareCancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer prepareCancel()

		downloadURL := data.DirectURL
		var selected services.Format
		for _, f := range media.Formats {
			if f.Quality == data.Quality {
				downloadURL = f.URL
				selected = f
				break
			}
		}

		if downloadURL == "" && len(media.Formats) > 0 {
			selected = media.Formats[0]
			downloadURL = selected.URL
		}
		if dlSvc.SupportsAlbum(media) {
			if albumExceedsKnownUploadLimit(dlSvc, media, data.Quality) {
				fallbackURL := dlSvc.BuildDownAriaFallbackURL(data.URL)
				_ = sendOversizeFallbackCard(c, media, buildOversizeMarkup(lang, fallbackURL, data.URL))
				_ = c.Delete()
				_ = dlSvc.RecordDownload(context.Background(), userSvc, user.ID, media.Platform, data.URL, 0, false, map[string]any{
					"telegram_id": user.TelegramID,
					"tier":        user.Tier,
					"quality":     data.Quality,
					"is_album":    true,
				})
				return nil
			}

			album, err := dlSvc.PrepareAlbum(prepareCtx, media, data.Quality, data.URL)
			if err != nil {
				_, _ = c.Bot().Edit(progressMsg, i18n.T(lang, "download_failed", err.Error()))
				_ = dlSvc.RecordDownload(context.Background(), userSvc, user.ID, media.Platform, data.URL, 0, false, map[string]any{
					"telegram_id": user.TelegramID,
					"tier":        user.Tier,
					"quality":     data.Quality,
					"is_album":    true,
				})
				return nil
			}
			defer dlSvc.CleanupPreparedAlbum(album)
			if !dlSvc.EvaluateAlbumPolicy(album.TotalBytes, album.Items).AllowUpload {
				fallbackURL := dlSvc.BuildDownAriaFallbackURL(data.URL)
				_ = sendOversizeFallbackCard(c, media, buildOversizeMarkup(lang, fallbackURL, data.URL))
				_ = c.Delete()
				_ = dlSvc.RecordDownload(context.Background(), userSvc, user.ID, media.Platform, data.URL, 0, false, map[string]any{
					"telegram_id": user.TelegramID,
					"tier":        user.Tier,
					"quality":     data.Quality,
					"is_album":    true,
				})
				return nil
			}
			selectedLabel := qualityLabel
			if len(album.Items) > 0 && album.Items[0] != nil {
				selectedLabel = data.Quality
			}
			_, _ = c.Bot().Edit(progressMsg, progressText(i18n.T(lang, "uploading_quality", selectedLabel), 8, 8))
			success, _ := sendPreparedAlbum(c, media, album, nil)
			_ = dlSvc.RecordDownload(context.Background(), userSvc, user.ID, media.Platform, data.URL, album.TotalBytes, success, map[string]any{
				"telegram_id": user.TelegramID,
				"tier":        user.Tier,
				"quality":     data.Quality,
				"is_album":    true,
			})
			if !success {
				return c.Send(i18n.T(lang, "send_file_failed"))
			}
			return nil
		}
		selected.URL = downloadURL
		selected.Quality = data.Quality
		selectedLabel := displayQuality(selected)
		if strings.TrimSpace(selected.Quality) == "" {
			selected.Quality = selectedLabel
		}
		data.Quality = selected.Quality

		if exceedsKnownUploadLimit(dlSvc, selected) {
			fallbackURL := dlSvc.BuildDownAriaFallbackURL(data.URL)
			_ = sendOversizeFallbackCard(c, media, buildOversizeMarkup(lang, fallbackURL, data.URL))
			_ = c.Delete()
			_ = dlSvc.RecordDownload(context.Background(), userSvc, user.ID, media.Platform, data.URL, 0, false, map[string]any{
				"telegram_id": user.TelegramID,
				"tier":        user.Tier,
				"quality":     data.Quality,
			})
			return nil
		}

		prepared, err := dlSvc.PrepareDownload(prepareCtx, media, selected, data.URL)
		if err != nil {
			_, _ = c.Bot().Edit(progressMsg, i18n.T(lang, "download_failed", err.Error()))
			_ = dlSvc.RecordDownload(context.Background(), userSvc, user.ID, media.Platform, data.URL, 0, false, map[string]any{
				"telegram_id": user.TelegramID,
				"tier":        user.Tier,
				"quality":     data.Quality,
			})
			return nil
		}
		defer dlSvc.CleanupPreparedDownload(prepared)

		if prepared == nil {
			_, _ = c.Bot().Edit(progressMsg, i18n.T(lang, "download_failed", i18n.T(lang, "error_generic")))
			_ = dlSvc.RecordDownload(context.Background(), userSvc, user.ID, media.Platform, data.URL, 0, false, map[string]any{
				"telegram_id": user.TelegramID,
				"tier":        user.Tier,
				"quality":     data.Quality,
			})
			return nil
		}

		if !dlSvc.EvaluateSendPolicy(prepared.SizeBytes).AllowUpload {
			fallbackURL := dlSvc.BuildDownAriaFallbackURL(data.URL)
			_ = sendOversizeFallbackCard(c, media, buildOversizeMarkup(lang, fallbackURL, data.URL))
			_ = c.Delete()
			_ = dlSvc.RecordDownload(context.Background(), userSvc, user.ID, media.Platform, data.URL, 0, false, map[string]any{
				"telegram_id": user.TelegramID,
				"tier":        user.Tier,
				"quality":     data.Quality,
			})
			return nil
		}
		_, _ = c.Bot().Edit(progressMsg, progressText(i18n.T(lang, "uploading_quality", selectedLabel), 8, 8))

		success, _ := sendPreparedMedia(c, media, prepared, buildOriginOnlyMarkup(lang, data.URL))

		_ = dlSvc.RecordDownload(context.Background(), userSvc, user.ID, media.Platform, data.URL, prepared.SizeBytes, success, map[string]any{
			"telegram_id": user.TelegramID,
			"tier":        user.Tier,
			"quality":     data.Quality,
		})

		if !success {
			return c.Send(i18n.T(lang, "send_file_failed"))
		}
		return nil
	}
}

func sendPreparedAlbum(c tele.Context, media *services.Media, album *services.PreparedAlbum, markup *tele.ReplyMarkup) (bool, error) {
	if album == nil || len(album.Items) == 0 {
		return false, fmt.Errorf("prepared album missing items")
	}
	items := make(tele.Album, 0, len(album.Items))
	files := make([]*os.File, 0, len(album.Items))
	defer func() {
		for _, file := range files {
			_ = file.Close()
		}
	}()
	for _, item := range album.Items {
		if item == nil || strings.TrimSpace(item.FilePath) == "" {
			continue
		}
		file, err := os.Open(item.FilePath)
		if err != nil {
			return false, err
		}
		files = append(files, file)
		if strings.HasPrefix(strings.ToLower(item.ContentType), "image/") {
			items = append(items, &tele.Photo{File: tele.FromReader(file), Caption: "", CaptionAbove: false})
			continue
		}
		items = append(items, &tele.Document{File: tele.FromReader(file), FileName: item.FileName})
	}
	if len(items) == 0 {
		return false, fmt.Errorf("prepared album contains no sendable items")
	}
	items.SetCaption(buildFinalCaption(media, album.Items[0]))
	if err := c.SendAlbum(items, &tele.SendOptions{ParseMode: tele.ModeHTML}); err != nil {
		return false, err
	}
	if markup != nil {
		_, err := c.Bot().Send(c.Chat(), buildFinalCaption(media, album.Items[0]), &tele.SendOptions{ParseMode: tele.ModeHTML}, markup)
		if err != nil {
			return false, err
		}
	}
	return true, nil
}

func resolveCallbackAction(c tele.Context) (action string, payload string) {
	if c == nil || c.Callback() == nil {
		return "", ""
	}
	raw := strings.TrimSpace(c.Callback().Data)
	raw = strings.TrimPrefix(raw, "\f")
	if unique := strings.TrimSpace(c.Callback().Unique); unique != "" {
		payload = strings.TrimSpace(c.Data())
		if payload == "" && strings.HasPrefix(raw, unique) {
			if parts := strings.SplitN(raw, "|", 2); len(parts) == 2 {
				payload = strings.TrimSpace(parts[1])
			}
		}
		return unique, payload
	}
	if raw == "" {
		return "", ""
	}
	parts := strings.SplitN(raw, "|", 2)
	action = strings.TrimSpace(parts[0])
	if len(parts) == 2 {
		payload = strings.TrimSpace(parts[1])
	}
	return action, payload
}

func sendPreparedMedia(c tele.Context, media *services.Media, prepared *services.PreparedDownload, markup *tele.ReplyMarkup) (bool, error) {
	if prepared == nil || strings.TrimSpace(prepared.FilePath) == "" {
		return false, fmt.Errorf("prepared download missing file path")
	}
	file, err := os.Open(prepared.FilePath)
	if err != nil {
		return false, err
	}
	defer file.Close()

	caption := buildFinalCaption(media, prepared)

	if strings.HasPrefix(strings.ToLower(prepared.ContentType), "video/") {
		_, err = c.Bot().Send(c.Chat(), &tele.Video{
			File:     tele.FromReader(file),
			FileName: prepared.FileName,
			Caption:  caption,
		}, &tele.SendOptions{ParseMode: tele.ModeHTML}, markup)
	} else {
		_, err = c.Bot().Send(c.Chat(), &tele.Document{
			File:     tele.FromReader(file),
			FileName: prepared.FileName,
			Caption:  caption,
		}, &tele.SendOptions{ParseMode: tele.ModeHTML}, markup)
	}
	return err == nil, err
}

func buildFinalCaption(media *services.Media, prepared *services.PreparedDownload) string {
	title := prepared.FileName
	if media != nil && strings.TrimSpace(media.Title) != "" {
		title = media.Title
	}
	author := ""
	if media != nil {
		author = firstNonEmptyString(string(media.Username), string(media.Author), string(media.Uploader), string(media.Channel))
	}
	title = htmlEscape(strings.TrimSpace(title))
	if author == "" {
		return fmt.Sprintf("<blockquote>%s</blockquote>", title)
	}
	author = strings.TrimSpace(author)
	if !strings.HasPrefix(author, "@") {
		author = "@" + author
	}
	return fmt.Sprintf("%s\n<blockquote>%s</blockquote>", htmlEscape(author), title)
}

func htmlEscape(value string) string {
	replacer := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return replacer.Replace(value)
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// formatSize formats bytes to human-readable string
func formatSize(bytes int64) string {
	if bytes < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(bytes)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(bytes)/(1024*1024))
}
