package handlers

import (
	"context"

	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	tele "gopkg.in/telebot.v4"
)

func InlineHandler(dlSvc *services.DownloadService) tele.HandlerFunc {
	return func(c tele.Context) error {
		queryObj := c.Query()
		if queryObj == nil {
			return nil
		}

		lang := i18n.DetectLang(c.Sender())
		query := c.Data()

		if query == "" {
			results := tele.Results{&tele.ArticleResult{Title: i18n.T(lang, "inline_help_title"), Text: i18n.T(lang, "inline_help_text")}}
			results[0].SetResultID("help")
			return c.Answer(&tele.QueryResponse{Results: results, CacheTime: 60, IsPersonal: true})
		}

		media, err := dlSvc.Extract(context.Background(), query)
		if err != nil {
			results := tele.Results{&tele.ArticleResult{Title: i18n.T(lang, "inline_error"), Text: i18n.T(lang, "inline_error_detail", err.Error())}}
			results[0].SetResultID("error")
			return c.Answer(&tele.QueryResponse{Results: results, CacheTime: 10, IsPersonal: true})
		}

		results := tele.Results{&tele.ArticleResult{Title: i18n.T(lang, "btn_download_quality", media.Title), Description: i18n.T(lang, "btn_platform", media.Platform), Text: query}}
		results[0].SetResultID("download")
		return c.Answer(&tele.QueryResponse{Results: results, CacheTime: 30, IsPersonal: true})
	}
}
