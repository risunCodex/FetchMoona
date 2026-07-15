package accounts

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// GetDailyUsage returns a user's current UTC-day global usage. It never
// exposes credentials, telemetry, or another user's data.
func (s *Store) GetDailyUsage(ctx context.Context, userID string) (DailyUsage, error) {
	if !validUUID(userID) {
		return DailyUsage{}, ErrInvalidUserID
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return DailyUsage{}, fmt.Errorf("accounts: begin usage summary: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL TIME ZONE 'UTC'`); err != nil {
		return DailyUsage{}, fmt.Errorf("accounts: set UTC usage timezone: %w", err)
	}
	user, err := scanUser(tx.QueryRow(ctx, `
		SELECT id, email, username, password_hash, role, plan, daily_quota_limit, status,
		       created_at, updated_at
		FROM users WHERE id = $1`, userID))
	if err == pgx.ErrNoRows {
		return DailyUsage{}, ErrUserNotFound
	}
	if err != nil {
		return DailyUsage{}, fmt.Errorf("accounts: load usage user: %w", err)
	}
	if err := userStatusError(user.Status); err != nil {
		return DailyUsage{}, err
	}
	resetAt, usageDate, err := utcQuotaDay(ctx, tx)
	if err != nil {
		return DailyUsage{}, err
	}
	var totalUsed, webUsed, apiUsed, telegramUsed int
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(total_used, 0), COALESCE(web_used, 0), COALESCE(api_used, 0), COALESCE(telegram_used, 0)
		FROM (SELECT $2::date AS usage_date) AS today
		LEFT JOIN user_daily_usage usage
		  ON usage.user_id = $1 AND usage.usage_date = today.usage_date`, userID, usageDate).
		Scan(&totalUsed, &webUsed, &apiUsed, &telegramUsed); err != nil {
		return DailyUsage{}, fmt.Errorf("accounts: load daily usage: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return DailyUsage{}, fmt.Errorf("accounts: commit usage summary: %w", err)
	}
	return DailyUsage{
		User:         user,
		UsageDate:    usageDate,
		TotalUsed:    totalUsed,
		WebUsed:      webUsed,
		APIUsed:      apiUsed,
		TelegramUsed: telegramUsed,
		Remaining:    max(0, user.DailyQuotaLimit-totalUsed),
		ResetAt:      resetAt,
	}, nil
}
