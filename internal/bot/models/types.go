package models

import (
	"time"

	tele "gopkg.in/telebot.v4"
)

const (
	RoleAdmin = "admin"

	PlanFree    = "free"
	PlanPremium = "premium"
	PlanVIP     = "vip"
)

const userKey = "bot_user"

type User struct {
	ID             string     `db:"id"`
	TelegramID     int64      `db:"telegram_id"`
	Username       *string    `db:"username"`
	Plan           string     `db:"plan"`
	PlanExpiresAt  *time.Time `db:"plan_expires_at"`
	IsBanned       bool       `db:"is_banned"`
	TotalDownloads int        `db:"total_downloads"`
	LinkedUserID   *string    `db:"linked_user_id"`
	CreatedAt      time.Time  `db:"created_at"`
}

type DownloadRequest struct {
	URL     string
	Quality string
	Format  string
}

func WithUser(c tele.Context, u *User) {
	c.Set(userKey, u)
}

func UserFromCtx(c tele.Context) (*User, bool) {
	u, ok := c.Get(userKey).(*User)
	return u, ok
}
