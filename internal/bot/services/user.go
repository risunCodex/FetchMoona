package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"fetchmoona/internal/bot/config"
	"fetchmoona/internal/bot/models"

	"github.com/jackc/pgx/v5/pgxpool"
)

type UserService struct {
	db  *pgxpool.Pool
	cfg *config.Config
}

type DownloadChoice struct {
	URL     string `json:"url"`
	Quality string `json:"quality"`
}

func NewUserService(cfg *config.Config) *UserService {
	pool, err := pgxpool.New(context.Background(), cfg.DatabaseURL)
	if err != nil {
		panic(err)
	}
	return &UserService{db: pool, cfg: cfg}
}

func (s *UserService) GetOrCreate(ctx context.Context, telegramID int64, username string) (*models.User, error) {
	var user models.User

	// Auto-downgrade expired VIP
	_, _ = s.db.Exec(ctx, `
		UPDATE accounts.users 
		SET tier = 'free' 
		WHERE telegram_id = $1 
		AND tier = 'premium' 
		AND tier_expires_at IS NOT NULL 
		AND tier_expires_at < NOW()
	`, telegramID)

	err := s.db.QueryRow(ctx, `
		INSERT INTO accounts.users (id, email, telegram_id, telegram_username, role, tier, last_bot_interaction_at)
		VALUES (gen_random_uuid(), 'tg_' || $1 || '@telegram.bot', $1, $2, 'user', 'free', NOW())
		ON CONFLICT (telegram_id) DO UPDATE SET 
			telegram_username = EXCLUDED.telegram_username,
			last_bot_interaction_at = NOW()
		RETURNING id, telegram_id, telegram_username, role, tier, tier_expires_at, bot_blocked, created_at
	`, telegramID, sql.NullString{String: username, Valid: username != ""}).Scan(
		&user.ID, &user.TelegramID, &user.TelegramUsername, &user.Role, &user.Tier, &user.TierExpiresAt, &user.BotBlocked, &user.CreatedAt,
	)
	return &user, err
}

func (s *UserService) GetStats(ctx context.Context, userID string) (total, today int, err error) {
	err = s.db.QueryRow(ctx, `
		SELECT 
			COUNT(*) FILTER (WHERE status = 'success' AND event_type = 'download') as total,
			COUNT(*) FILTER (WHERE status = 'success' AND event_type = 'download' AND created_at > NOW() - INTERVAL '1 day') as today
		FROM metrics.events WHERE user_id = $1
	`, userID).Scan(&total, &today)
	return
}

func (s *UserService) SaveDownloadChoice(ctx context.Context, telegramID int64, token, url, quality string, ttl time.Duration) error {
	payload, err := json.Marshal(map[string]DownloadChoice{token: {URL: url, Quality: quality}})
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `
		INSERT INTO accounts.bot_sessions (telegram_id, state, data, expires_at, updated_at)
		VALUES ($1, 'download_choice', $2::jsonb, NOW() + ($3 * INTERVAL '1 second'), NOW())
		ON CONFLICT (telegram_id) DO UPDATE SET
			state = 'download_choice',
			data = accounts.bot_sessions.data || EXCLUDED.data,
			expires_at = GREATEST(accounts.bot_sessions.expires_at, EXCLUDED.expires_at),
			updated_at = NOW()
	`, telegramID, string(payload), int64(ttl.Seconds()))
	return err
}

func (s *UserService) GetDownloadChoice(ctx context.Context, telegramID int64, token string) (*DownloadChoice, error) {
	var raw []byte
	err := s.db.QueryRow(ctx, `
		SELECT data -> $2
		FROM accounts.bot_sessions
		WHERE telegram_id = $1 AND expires_at > NOW()
	`, telegramID, token).Scan(&raw)
	if err != nil {
		return nil, err
	}
	var choice DownloadChoice
	if err := json.Unmarshal(raw, &choice); err != nil {
		return nil, err
	}
	return &choice, nil
}

func (s *UserService) IsVIP(user *models.User) bool {
	if user.Tier != "premium" && user.Tier != "premium_plus" {
		return false
	}
	if user.TierExpiresAt != nil && user.TierExpiresAt.Before(time.Now()) {
		return false
	}
	return true
}

func (s *UserService) Exec(ctx context.Context, query string, args ...interface{}) (interface{}, error) {
	return s.db.Exec(ctx, query, args...)
}

func (s *UserService) Query(ctx context.Context, query string, args ...interface{}) (interface{}, error) {
	return s.db.Query(ctx, query, args...)
}
