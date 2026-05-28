package services

import (
	"context"
	"fmt"
	"time"

	"fetchmoona/internal/bot/models"
	"fetchmoona/internal/usage"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	queryTimeoutRead  = 5 * time.Second
	queryTimeoutWrite = 3 * time.Second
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
	MediaJSON []byte `json:"media_json,omitempty"`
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
	ctx, cancel := context.WithTimeout(ctx, queryTimeoutWrite)
	defer cancel()

	var user models.User
	userID := uuid.New().String()

	err := s.db.QueryRow(ctx, `
		INSERT INTO public.telegram_users (id, telegram_id, username)
		VALUES ($1, $2, $3)
		ON CONFLICT (telegram_id) DO UPDATE SET
			username = EXCLUDED.username,
			updated_at = NOW()
		RETURNING id, telegram_id, username, plan, plan_expires_at, is_banned, total_downloads, linked_user_id, created_at
	`, userID, telegramID, nullableString(username)).Scan(
		&user.ID, &user.TelegramID, &user.Username,
		&user.Plan, &user.PlanExpiresAt, &user.IsBanned,
		&user.TotalDownloads, &user.LinkedUserID, &user.CreatedAt,
	)
	return &user, err
}

func (s *UserService) EnsureAdminProfile(ctx context.Context, telegramID int64) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeoutWrite)
	defer cancel()

	_, err := s.db.Exec(ctx, `
		UPDATE public.telegram_users
		SET plan = $2,
		    plan_expires_at = NULL,
		    is_banned = false,
		    updated_at = NOW()
		WHERE telegram_id = $1
	`, telegramID, models.PlanVIP)
	return err
}

func (s *UserService) GetStats(ctx context.Context, userID string) (total, today int, err error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeoutRead)
	defer cancel()

	err = s.db.QueryRow(ctx, `
		SELECT
			total_downloads,
			0
		FROM public.telegram_users WHERE id = $1
	`, userID).Scan(&total, &today)
	return
}

func (s *UserService) IncrementDownloads(ctx context.Context, telegramID int64) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeoutWrite)
	defer cancel()

	_, err := s.db.Exec(ctx, `
		UPDATE public.telegram_users
		SET total_downloads = total_downloads + 1, updated_at = NOW()
		WHERE telegram_id = $1
	`, telegramID)
	return err
}

func (s *UserService) LinkAccount(ctx context.Context, telegramID int64, token string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeoutWrite)
	defer cancel()

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var linkedUserID string
	err = tx.QueryRow(ctx, `
		UPDATE public.telegram_link_tokens
		SET used = true
		WHERE token = $1
		  AND used = false
		  AND expires_at > NOW()
		RETURNING user_id
	`, token).Scan(&linkedUserID)
	if err != nil {
		return fmt.Errorf("invalid or expired token")
	}

	_, err = tx.Exec(ctx, `
		UPDATE public.telegram_users
		SET linked_user_id = $2, updated_at = NOW()
		WHERE telegram_id = $1
	`, telegramID, linkedUserID)
	if err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (s *UserService) IsVIP(user *models.User) bool {
	if user.Plan != models.PlanPremium && user.Plan != models.PlanVIP {
		return false
	}
	if user.PlanExpiresAt != nil && user.PlanExpiresAt.Before(time.Now()) {
		return false
	}
	return true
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

func (s *UserService) Exec(ctx context.Context, query string, args ...interface{}) (interface{}, error) {
	return s.db.Exec(ctx, query, args...)
}

func (s *UserService) Query(ctx context.Context, query string, args ...interface{}) (interface{}, error) {
	return s.db.Query(ctx, query, args...)
}

func (s *UserService) DB() *pgxpool.Pool {
	return s.db
}

func IsTelegramServiceBlocked(ctx context.Context, db *pgxpool.Pool) bool {
	if db == nil {
		return false
	}
	return usage.NewAvailService(db, 15*time.Second).IsBlocked(ctx, usage.ServiceTelegram)
}
