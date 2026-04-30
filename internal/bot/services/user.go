package services

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"fetchmoona/internal/bot/models"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type UserService struct {
	db *pgxpool.Pool
}

type DownloadChoice struct {
	URL     string `json:"url"`
	Quality string `json:"quality"`
}

func NewUserService(pool *pgxpool.Pool) *UserService {
	return &UserService{db: pool}
}

func nullableString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (s *UserService) GetOrCreate(ctx context.Context, telegramID int64, username string) (*models.User, error) {
	var user models.User
	userID := uuid.New().String()
	email := fmt.Sprintf("tg_%d@telegram.bot", telegramID)

	_, _ = s.db.Exec(ctx, `
		UPDATE public.users 
		SET tier = $2 
		WHERE telegram_id = $1 
		AND tier = $3 
		AND tier_expires_at IS NOT NULL 
		AND tier_expires_at < NOW()
	`, telegramID, models.TierFree, models.TierPremium)

	err := s.db.QueryRow(ctx, `
		INSERT INTO public.users (id, email, telegram_id, telegram_username, role, tier, last_bot_interaction_at)
		VALUES ($1, $2, $3, $4, $5, $6, NOW())
		ON CONFLICT (telegram_id) DO UPDATE SET 
			telegram_username = EXCLUDED.telegram_username,
			last_bot_interaction_at = NOW()
		RETURNING id, telegram_id, telegram_username, role, tier, tier_expires_at, bot_blocked, created_at
	`, userID, email, telegramID, nullableString(username), models.RoleUser, models.TierFree).Scan(
		&user.ID, &user.TelegramID, &user.TelegramUsername, &user.Role, &user.Tier, &user.TierExpiresAt, &user.BotBlocked, &user.CreatedAt,
	)
	return &user, err
}

func (s *UserService) EnsureAdminProfile(ctx context.Context, telegramID int64) error {
	_, err := s.db.Exec(ctx, `
		UPDATE public.users
		SET role = $2,
		    tier = $3,
		    tier_expires_at = NULL,
		    bot_blocked = false,
		    last_bot_interaction_at = NOW()
		WHERE telegram_id = $1
	`, telegramID, models.RoleAdmin, models.TierPremiumPlus)
	return err
}

func (s *UserService) GetStats(ctx context.Context, userID string) (total, today int, err error) {
	err = s.db.QueryRow(ctx, `
		SELECT 
			COUNT(*) FILTER (WHERE status = 'success' AND event_type = 'download') as total,
			COUNT(*) FILTER (WHERE status = 'success' AND event_type = 'download' AND created_at > NOW() - INTERVAL '1 day') as today
		FROM public.events WHERE user_id = $1
	`, userID).Scan(&total, &today)
	return
}

func (s *UserService) SaveDownloadChoice(ctx context.Context, telegramID int64, token, url, quality string, ttl time.Duration) error {
	payload, err := json.Marshal(map[string]DownloadChoice{token: {URL: url, Quality: quality}})
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `
		INSERT INTO public.bot_sessions (telegram_id, state, data, expires_at, updated_at)
		VALUES ($1, 'download_choice', $2::jsonb, NOW() + ($3 * INTERVAL '1 second'), NOW())
		ON CONFLICT (telegram_id) DO UPDATE SET
			state = 'download_choice',
			data = public.bot_sessions.data || EXCLUDED.data,
			expires_at = GREATEST(public.bot_sessions.expires_at, EXCLUDED.expires_at),
			updated_at = NOW()
	`, telegramID, string(payload), int64(ttl.Seconds()))
	return err
}

func (s *UserService) GetDownloadChoice(ctx context.Context, telegramID int64, token string) (*DownloadChoice, error) {
	var raw []byte
	err := s.db.QueryRow(ctx, `
		SELECT data -> $2
		FROM public.bot_sessions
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
	if user.Tier != models.TierPremium && user.Tier != models.TierPremiumPlus {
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

func (s *UserService) DB() *pgxpool.Pool {
	return s.db
}
