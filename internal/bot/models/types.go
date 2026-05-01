package models

import "time"

const (
	RoleAdmin = "admin"

	PlanFree    = "free"
	PlanPremium = "premium"
	PlanVIP     = "vip"
)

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
