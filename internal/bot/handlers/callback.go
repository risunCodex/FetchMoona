package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"
	"fetchmoona/internal/extract"

	tele "gopkg.in/telebot.v4"
)

type CallbackData struct {
	Token     string
	URL       string
	Quality   string
	DirectURL string
}

func CallbackHandler(userSvc *services.UserService, dlSvc *services.DownloadService, rateSvc *services.RateLimitService, workerPool *services.BotWorkerPool) tele.HandlerFunc {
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

		workCtx, workCancel := context.WithTimeout(context.Background(), workTimeout)
		defer workCancel()

		if err := workerPool.Acquire(workCtx); err != nil {
			return c.Respond(&tele.CallbackResponse{Text: i18n.T(lang, "server_busy"), ShowAlert: true})
		}
		poolReleased := false
		releasePool := func() {
			if !poolReleased {
				poolReleased = true
				workerPool.Release()
			}
		}
		defer releasePool()

		user, err := userSvc.GetOrCreate(workCtx, c.Sender().ID, c.Sender().Username)
		if err != nil {
			return c.Respond(&tele.CallbackResponse{Text: i18n.T(lang, "error_generic"), ShowAlert: true})
		}
		if services.IsTelegramServiceBlocked(workCtx, userSvc.DB()) {
			return c.Respond(&tele.CallbackResponse{Text: i18n.T(lang, "maintenance_mode"), ShowAlert: true})
		}

		var cachedMedia *services.Media
		if data.Token != "" {
			choice, err := userSvc.GetDownloadChoice(workCtx, user.TelegramID, data.Token)
			if err != nil {
				return c.Respond(&tele.CallbackResponse{Text: i18n.T(lang, "error_generic"), ShowAlert: true})
			}
			data.URL = choice.URL
			data.Quality = choice.Quality
			if strings.TrimSpace(choice.DirectURL) != "" {
				data.DirectURL = choice.DirectURL
			}
			if len(choice.MediaJSON) > 0 {
				var m services.Media
				if json.Unmarshal(choice.MediaJSON, &m) == nil {
					cachedMedia = &m
				}
			}
		}

		allowed, _, err := rateSvc.Check(workCtx, user.TelegramID, user.Plan)
		if err == nil && !allowed {
			return c.Respond(&tele.CallbackResponse{Text: i18n.T(lang, "limit_reached"), ShowAlert: true})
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
			progressMsg = nil
		}
		defer func() {
			if progressMsg != nil {
				_ = c.Bot().Delete(progressMsg)
			}
		}()

		var media *services.Media
		if cachedMedia != nil {
			media = cachedMedia
		} else {
			err = retryWithProgress(retryInput{
				ctx: workCtx, bot: c.Bot(), msg: progressMsg, lang: lang,
				label: progressText(i18n.T(lang, "sending_quality", qualityLabel), 3, 8),
				cfg:   services.DefaultRetryConfig(),
				fn: func() error {
					extractCtx, extractCancel := context.WithTimeout(workCtx, extractTimeout)
					defer extractCancel()
					var extractErr error
					media, extractErr = dlSvc.Extract(extractCtx, data.URL)
					return extractErr
				},
			})
			if err != nil {
				if progressMsg != nil {
					_, _ = c.Bot().Edit(progressMsg, i18n.T(lang, "download_failed", err.Error()))
				}
				return nil
			}
		}

		if err := rateSvc.DelayForPlan(workCtx, user.Plan); err != nil {
			return err
		}

		if !dlSvc.SupportsTelegramDirect(media) {
			releasePool()
			sendOversizeAndCleanup(fallbackInput{c: c, dlSvc: dlSvc, lang: lang, media: media, url: data.URL, progressMsg: progressMsg})
			return nil
		}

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
				releasePool()
				sendOversizeAndCleanup(fallbackInput{c: c, dlSvc: dlSvc, lang: lang, media: media, url: data.URL, progressMsg: progressMsg})
				return nil
			}

			var album *services.PreparedAlbum
			err = retryWithProgress(retryInput{
				ctx: workCtx, bot: c.Bot(), msg: progressMsg, lang: lang,
				label: progressText(i18n.T(lang, "sending_quality", qualityLabel), 3, 8),
				cfg:   services.DefaultRetryConfig(),
				fn: func() error {
					albumPrepareCtx, albumPrepareCancel := context.WithTimeout(workCtx, prepareTimeout)
					defer albumPrepareCancel()
					var albumErr error
					album, albumErr = dlSvc.PrepareAlbum(albumPrepareCtx, media, data.Quality, data.URL)
					return albumErr
				},
			})
			if err != nil {
				if progressMsg != nil {
					_, _ = c.Bot().Edit(progressMsg, i18n.T(lang, "download_failed", err.Error()))
				}
				return nil
			}
			defer dlSvc.CleanupPreparedAlbum(album)
			if !dlSvc.EvaluateAlbumPolicy(album.TotalBytes, album.Items).AllowUpload {
				releasePool()
				sendOversizeAndCleanup(fallbackInput{c: c, dlSvc: dlSvc, lang: lang, media: media, url: data.URL, progressMsg: progressMsg})
				return nil
			}
			selectedLabel := qualityLabel
			if len(album.Items) > 0 && album.Items[0] != nil {
				selectedLabel = data.Quality
			}
			if progressMsg != nil {
				_, _ = c.Bot().Edit(progressMsg, progressText(i18n.T(lang, "uploading_quality", selectedLabel), 8, 8))
			}
			releasePool()
			success, _ := sendPreparedAlbum(c, media, album, nil)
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
			releasePool()
			sendOversizeAndCleanup(fallbackInput{c: c, dlSvc: dlSvc, lang: lang, media: media, url: data.URL, progressMsg: progressMsg})
			return nil
		}

		var prepared *services.PreparedDownload
		err = retryWithProgress(retryInput{
			ctx: workCtx, bot: c.Bot(), msg: progressMsg, lang: lang,
			label: progressText(i18n.T(lang, "sending_quality", qualityLabel), 3, 8),
			cfg:   services.DefaultRetryConfig(),
			fn: func() error {
				dlPrepareCtx, dlPrepareCancel := context.WithTimeout(workCtx, prepareTimeout)
				defer dlPrepareCancel()
				var dlErr error
				prepared, dlErr = dlSvc.PrepareDownload(dlPrepareCtx, media, selected, data.URL)
				return dlErr
			},
		})
		if err != nil {
			if progressMsg != nil {
				_, _ = c.Bot().Edit(progressMsg, i18n.T(lang, "download_failed", err.Error()))
			}
			return nil
		}
		defer dlSvc.CleanupPreparedDownload(prepared)

		if prepared == nil {
			if progressMsg != nil {
				_, _ = c.Bot().Edit(progressMsg, i18n.T(lang, "download_failed", i18n.T(lang, "error_generic")))
			}
			return nil
		}

		if !dlSvc.EvaluateSendPolicy(prepared.SizeBytes).AllowUpload {
			releasePool()
			sendOversizeAndCleanup(fallbackInput{c: c, dlSvc: dlSvc, lang: lang, media: media, url: data.URL, progressMsg: progressMsg})
			return nil
		}
		if progressMsg != nil {
			_, _ = c.Bot().Edit(progressMsg, progressText(i18n.T(lang, "uploading_quality", selectedLabel), 8, 8))
		}

		releasePool()
		success, _ := sendPreparedMedia(c, media, prepared, buildOriginOnlyMarkup(lang, data.URL))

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
		author = extract.FirstNonEmpty(string(media.Username), string(media.Author), string(media.Uploader), string(media.Channel))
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

// formatSize formats bytes to human-readable string
func formatSize(bytes int64) string {
	if bytes < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(bytes)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(bytes)/(1024*1024))
}
