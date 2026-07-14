package accounts

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// GetDailyUsage returns one account's current UTC-day global usage. It never
// exposes credentials, telemetry, or another account's data.
func (s *Store) GetDailyUsage(ctx context.Context, accountID string) (DailyUsage, error) {
	if !validUUID(accountID) {
		return DailyUsage{}, ErrInvalidAccountID
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return DailyUsage{}, fmt.Errorf("accounts: begin usage summary: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL TIME ZONE 'UTC'`); err != nil {
		return DailyUsage{}, fmt.Errorf("accounts: set UTC usage timezone: %w", err)
	}
	account, err := s.accountByID(ctx, tx, accountID)
	if err == pgx.ErrNoRows {
		return DailyUsage{}, ErrAccountNotFound
	}
	if err != nil {
		return DailyUsage{}, fmt.Errorf("accounts: load usage account: %w", err)
	}
	if err := accountStatusError(account.Status); err != nil {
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
		LEFT JOIN account_daily_usage usage
		  ON usage.account_id = $1 AND usage.usage_date = today.usage_date`, accountID, usageDate).
		Scan(&totalUsed, &webUsed, &apiUsed, &telegramUsed); err != nil {
		return DailyUsage{}, fmt.Errorf("accounts: load daily usage: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return DailyUsage{}, fmt.Errorf("accounts: commit usage summary: %w", err)
	}
	return DailyUsage{
		Account:      account,
		UsageDate:    usageDate,
		TotalUsed:    totalUsed,
		WebUsed:      webUsed,
		APIUsed:      apiUsed,
		TelegramUsed: telegramUsed,
		Remaining:    max(0, account.DailyQuotaLimit-totalUsed),
		ResetAt:      resetAt,
	}, nil
}
