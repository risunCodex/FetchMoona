package handlers

import (
	"context"
	"fmt"

	"fetchmoona/internal/bot/i18n"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func HelpHandler(ctx context.Context, b *bot.Bot, update *models.Update) {
	lang := i18n.DetectLang(update.Message.From)

	msg := fmt.Sprintf(`%s

%s
/start - %s
/help - %s
/status - %s
/history - %s

%s
/refer - %s
/redeem <code> - %s

%s
/stats - %s
/vip <id> <days> - %s
/ban <id> - %s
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
		i18n.T(lang, "help_cmd_history"),
		i18n.T(lang, "help_referral"),
		i18n.T(lang, "help_cmd_refer"),
		i18n.T(lang, "help_cmd_redeem"),
		i18n.T(lang, "help_admin"),
		i18n.T(lang, "help_cmd_stats"),
		i18n.T(lang, "help_cmd_vip"),
		i18n.T(lang, "help_cmd_ban"),
		i18n.T(lang, "help_cmd_broadcast"),
		i18n.T(lang, "help_usage"),
		i18n.T(lang, "help_example"),
	)

	b.SendMessage(ctx, &bot.SendMessageParams{
		ChatID: update.Message.Chat.ID,
		Text:   msg,
	})
}
