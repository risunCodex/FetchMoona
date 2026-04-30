package services

import (
	"context"
	"fmt"
	"time"

	"fetchmoona/internal/bot/models"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type UserService struct {
	db       *pgxpool.Pool
	sessions BotSessionStore
}

type DownloadChoice struct {
	URL       string `json:"url"`
	Quality   string `json:"quality"`
	DirectURL string `json:"direct_url,omitempty"`
	Platform  string `json:"platform,omitempty"`
	Title     string `json:"title,omitempty"`
}

func NewUserService(pool *pgxpool.Pool, sessions BotSessionStore) *UserService {
	return &UserService{db: pool, sessions: sessions}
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

func (s *UserService) SaveDownloadChoice(ctx context.Context, telegramID int64, token string, choice DownloadChoice, ttl time.Duration) error {
	if s.sessions == nil {
		return fmt.Errorf("bot session store is not configured")
	}
	return s.sessions.SaveDownloadChoice(ctx, telegramID, token, choice, ttl)
}

func (s *UserService) GetDownloadChoice(ctx context.Context, telegramID int64, token string) (*DownloadChoice, error) {
	if s.sessions == nil {
		return nil, fmt.Errorf("bot session store is not configured")
	}
	return s.sessions.GetDownloadChoice(ctx, telegramID, token)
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
