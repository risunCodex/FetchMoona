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
	markup := &tele.ReplyMarkup{}
	helpButton := markup.Data(i18n.T(lang, "menu_help_button"), "menu_help")
	statusButton := markup.Data(i18n.T(lang, "menu_status_button"), "menu_status")
	markup.Inline(markup.Row(helpButton, statusButton))
	return c.Send(i18n.T(lang, "default_invalid_menu"), markup)
}
