package handlers

import (
	"fmt"

	"fetchmoona/internal/bot/i18n"

	tele "gopkg.in/telebot.v4"
)

func HelpHandler(c tele.Context) error {
	lang := i18n.DetectLang(c.Sender())

	msg := fmt.Sprintf(`%s

%s
/start - %s
/help - %s
/status - %s
/link <token> - %s

%s
/stats - %s
/plan <id> <free|premium|vip> [days] - %s
/ban <id> - %s
/unban <id> - %s
/broadcast <msg> - %s

%s
%s
https://youtube.com/watch?v=...
https://instagram.com/p/...
https://tiktok.com/@user/video/...`,
		i18n.T(lang, "help_title"),
		i18n.T(lang, "help_main"),
		i18n.T(lang, "help_cmd_start"),
		i18n.T(lang, "help_cmd_help"),
		i18n.T(lang, "help_cmd_status"),
		i18n.T(lang, "help_cmd_link"),
		i18n.T(lang, "help_admin"),
		i18n.T(lang, "help_cmd_stats"),
		i18n.T(lang, "help_cmd_plan"),
		i18n.T(lang, "help_cmd_ban"),
		i18n.T(lang, "help_cmd_unban"),
		i18n.T(lang, "help_cmd_broadcast"),
		i18n.T(lang, "help_usage"),
		i18n.T(lang, "help_example"),
	)

	return c.Send(msg)
}
