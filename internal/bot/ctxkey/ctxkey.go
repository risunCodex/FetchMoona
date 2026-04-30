package ctxkey

import (
	"fetchmoona/internal/bot/models"

	tele "gopkg.in/telebot.v4"
)

const (
	userKey = "bot_user"
)

func WithUser(c tele.Context, u *models.User) {
	c.Set(userKey, u)
}

func UserFromCtx(c tele.Context) (*models.User, bool) {
	u, ok := c.Get(userKey).(*models.User)
	return u, ok
}
