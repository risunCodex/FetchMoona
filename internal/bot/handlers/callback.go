package handlers

import (
	"context"
	"fmt"
	"time"

	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	tele "gopkg.in/telebot.v4"
)

type CallbackData struct {
	Token   string
	URL     string
	Quality string
}

func CallbackHandler(userSvc *services.UserService, dlSvc *services.DownloadService, rateSvc *services.RateLimitService) tele.HandlerFunc {
	return func(c tele.Context) error {
		if c.Callback() == nil {
			return nil
		}

		lang := i18n.DetectLang(c.Sender())

		if c.Callback().Unique != "download_quality" {
			return nil
		}
		data := CallbackData{Token: c.Data()}

		user, _ := userSvc.GetOrCreate(context.Background(), c.Sender().ID, c.Sender().Username)
		if data.Token != "" {
			choice, err := userSvc.GetDownloadChoice(context.Background(), user.TelegramID, data.Token)
			if err != nil {
				return c.Respond(&tele.CallbackResponse{Text: i18n.T(lang, "error_generic"), ShowAlert: true})
			}
			data.URL = choice.URL
			data.Quality = choice.Quality
		}

		allowed, _, err := rateSvc.Check(context.Background(), user.TelegramID, user.Tier)
		if err == nil && !allowed {
			return c.Respond(&tele.CallbackResponse{Text: i18n.T(lang, "limit_reached"), ShowAlert: true})
		}

		if err := c.Respond(&tele.CallbackResponse{Text: i18n.T(lang, "processing")}); err != nil {
			return err
		}

		if err := c.Edit(i18n.T(lang, "downloading", data.Quality)); err != nil {
			return err
		}

		downloadCtx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()

		media, err := dlSvc.Extract(downloadCtx, data.URL)
		if err != nil {
			_ = c.Edit(i18n.T(lang, "download_failed", err.Error()))
			return nil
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
			_ = c.Edit(i18n.T(lang, "download_failed", err.Error()))
			_ = dlSvc.RecordDownload(context.Background(), userSvc, user.ID, media.Platform, data.URL, false)
			return nil
		}
		defer reader.Close()

		caption := i18n.T(lang, "download_success", media.Title, data.Quality)

		var sendErr error
		fileName := media.Title + ".mp4"
		if fileSize > 50*1024*1024 {
			_, sendErr = c.Bot().Send(c.Chat(), &tele.Document{
				File:     tele.FromReader(reader),
				FileName: fileName,
				Caption:  caption,
			})
		} else {
			_, sendErr = c.Bot().Send(c.Chat(), &tele.Video{
				File:     tele.FromReader(reader),
				FileName: fileName,
				Caption:  caption,
			})
		}

		success := sendErr == nil
		_ = dlSvc.RecordDownload(context.Background(), userSvc, user.ID, media.Platform, data.URL, success)

		_ = c.Delete()

		if !success {
			return c.Send(i18n.T(lang, "send_file_failed"))
		}
		return nil
	}
}

// formatSize formats bytes to human-readable string
func formatSize(bytes int64) string {
	if bytes < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(bytes)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(bytes)/(1024*1024))
}
