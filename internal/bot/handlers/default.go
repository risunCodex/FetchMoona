package handlers

import (
	"fetchmoona/internal/bot/i18n"

	tele "gopkg.in/telebot.v4"
)

func DefaultHandler(c tele.Context) error {
	if c.Message() == nil {
		return nil
	}

	lang := i18n.DetectLang(c.Sender())
	return c.Send(i18n.T(lang, "default_wip"))
}
