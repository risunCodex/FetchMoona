package models

import "time"

const (
	RoleUser  = "user"
	RoleAdmin = "admin"

	TierFree        = "free"
	TierPremium     = "premium"
	TierPremiumPlus = "premium_plus"
)

// User represents a bot user (maps to database users table)
type User struct {
	ID                   string     `db:"id"` // UUID
	TelegramID           int64      `db:"telegram_id"`
	TelegramUsername     *string    `db:"telegram_username"`
	Role                 string     `db:"role"`
	Tier                 string     `db:"tier"`
	TierExpiresAt        *time.Time `db:"tier_expires_at"`
	BotBlocked           bool       `db:"bot_blocked"`
	LastBotInteractionAt *time.Time `db:"last_bot_interaction_at"`
	CreatedAt            time.Time  `db:"created_at"`
}

// BotSession represents a user's bot session state
type BotSession struct {
	TelegramID int64                  `db:"telegram_id"`
	State      string                 `db:"state"`
	Data       map[string]interface{} `db:"data"`
	ExpiresAt  time.Time              `db:"expires_at"`
	UpdatedAt  time.Time              `db:"updated_at"`
}

// DownloadRequest represents a download request
type DownloadRequest struct {
	URL     string
	Quality string
	Format  string
}
