package handlers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"time"

	"fetchmoona/internal/bot/ctxkey"
	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	tele "gopkg.in/telebot.v4"
)

var urlRegex = regexp.MustCompile(`https?://[^\s]+`)

func DownloadHandler(userSvc *services.UserService, dlSvc *services.DownloadService, rateSvc *services.RateLimitService) tele.HandlerFunc {
	return func(c tele.Context) error {
		if c.Message() == nil || c.Text() == "" {
			return nil
		}

		url := urlRegex.FindString(c.Text())
		if url == "" {
			return DefaultHandler(c)
		}

		lang := i18n.DetectLang(c.Sender())
		user, ok := ctxkey.UserFromCtx(c)
		if !ok {
			return nil
		}

		allowed, _, err := rateSvc.Check(context.Background(), user.TelegramID, user.Tier)
		if err == nil && !allowed {
			return c.Send(i18n.T(lang, "limit_reached"))
		}

		msg, err := c.Bot().Send(c.Chat(), i18n.T(lang, "extracting"))
		if err != nil {
			return err
		}

		extractCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		media, err := dlSvc.Extract(extractCtx, url)
		if err != nil {
			_, _ = c.Bot().Edit(msg, i18n.T(lang, "download_failed", err.Error()))
			_ = dlSvc.RecordDownload(context.Background(), userSvc, user.ID, "unknown", url, false)
			return nil
		}

		if len(media.Formats) == 0 {
			_, _ = c.Bot().Edit(msg, i18n.T(lang, "no_formats"))
			_ = dlSvc.RecordDownload(context.Background(), userSvc, user.ID, media.Platform, url, false)
			return nil
		}

		markup := &tele.ReplyMarkup{}
		var rows []tele.Row
		for _, format := range media.Formats {
			token := newCallbackToken()
			if err := userSvc.SaveDownloadChoice(context.Background(), user.TelegramID, token, url, format.Quality, 30*time.Minute); err != nil {
				continue
			}
			button := markup.Data(i18n.T(lang, "btn_download_quality", format.Quality), "download_quality", token)
			rows = append(rows, markup.Row(button))
		}
		markup.Inline(rows...)

		_, err = c.Bot().Edit(msg, i18n.T(lang, "select_quality", media.Title, media.Platform), markup)
		return err
	}
}

func newCallbackToken() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return time.Now().Format("150405.000000000")
	}
	return hex.EncodeToString(b[:])
}
