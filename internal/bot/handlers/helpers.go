package handlers

import (
	"context"
	"fmt"

	"fetchmoona/internal/bot/i18n"
	"fetchmoona/internal/bot/services"

	tele "gopkg.in/telebot.v4"
)

type fallbackInput struct {
	c       tele.Context
	dlSvc   *services.DownloadService
	lang    i18n.Lang
	media   *services.Media
	url     string
	msg     *tele.Message
	progressMsg *tele.Message
}

func sendOversizeAndCleanup(in fallbackInput) {
	fallbackURL := in.dlSvc.BuildDownAriaFallbackURL(in.url)
	markup := buildOversizeMarkup(in.lang, fallbackURL, in.url)
	_ = in.c.Delete()
	_ = sendOversizeFallbackCard(in.c, in.lang, in.media, markup)
	if in.msg != nil {
		_ = in.c.Bot().Delete(in.msg)
	}
	if in.progressMsg != nil {
		_ = in.c.Bot().Delete(in.progressMsg)
	}
}

type retryInput struct {
	ctx      context.Context
	bot      tele.API
	msg      *tele.Message
	lang     i18n.Lang
	label    string
	cfg      services.RetryConfig
	fn       func() error
}

func retryWithProgress(in retryInput) error {
	in.cfg.OnRetry = func(nextAttempt int) {
		if in.msg != nil {
			_, _ = in.bot.Edit(in.msg, fmt.Sprintf("%s\nRetrying... (attempt %d/%d)",
				in.label, nextAttempt, in.cfg.MaxAttempts))
		}
	}
	return services.RetryWithBackoff(in.ctx, in.cfg, in.fn)
}
