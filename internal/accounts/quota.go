package accounts

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Consume atomically charges an active account's one UTC-day global quota.
// Channel counters are incremented only as attribution and always sum to Used.
func (s *Store) Consume(ctx context.Context, input ConsumeInput) (ConsumeResult, error) {
	input, err := ValidateConsumeInput(input)
	if err != nil {
		return ConsumeResult{}, err
	}
	tx, err := s.beginQuotaTx(ctx)
	if err != nil {
		return ConsumeResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	result, err := s.consumeTx(ctx, tx, input)
	if err != nil {
		return result, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ConsumeResult{}, fmt.Errorf("accounts: commit quota consumption: %w", err)
	}
	return result, nil
}

// ConsumeAndWriteUsage makes an allowed quota charge and its billing
// authorization event one transaction. It must run before execution: if the
// event cannot be stored, the quota increment rolls back and the caller must
// not execute the billed operation. A later handler failure is necessarily a
// separate, non-atomic outcome observation because user work may have begun.
func (s *Store) ConsumeAndWriteUsage(ctx context.Context, input ConsumeInput, event UsageEvent) (ConsumeResult, error) {
	input, err := ValidateConsumeInput(input)
	if err != nil {
		return ConsumeResult{}, err
	}
	if event.AccountID != input.AccountID || event.Channel != input.Channel ||
		!strings.EqualFold(event.Operation, input.Operation) || event.Outcome != UsageAllowed || event.Cost != input.Cost {
		return ConsumeResult{}, fmt.Errorf("%w: allowed billing event does not match charge", ErrTelemetryRequiredField)
	}
	if err := validateUsageEvent(event); err != nil {
		return ConsumeResult{}, err
	}
	event.Operation = strings.ToLower(strings.TrimSpace(event.Operation))
	event = redactUsageEventTelemetry(event, s.options.TelemetryPepper)
	tx, err := s.beginQuotaTx(ctx)
	if err != nil {
		return ConsumeResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	result, err := s.consumeTx(ctx, tx, input)
	if err != nil {
		return result, err
	}
	if err := writeUsageEvent(ctx, tx, event); err != nil {
		return ConsumeResult{}, fmt.Errorf("%w: %v", ErrTelemetryPersistence, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ConsumeResult{}, fmt.Errorf("accounts: commit billed telemetry: %w", err)
	}
	return result, nil
}

// ConsumeGuest atomically charges the database-backed policy for a hashed,
// channel-scoped guest identity. Raw addresses or client identifiers never enter PostgreSQL.
func (s *Store) ConsumeGuest(ctx context.Context, input GuestConsumeInput) (GuestConsumeResult, error) {
	input, err := ValidateGuestConsumeInput(input)
	if err != nil {
		return GuestConsumeResult{}, err
	}
	tx, err := s.beginQuotaTx(ctx)
	if err != nil {
		return GuestConsumeResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	resetAt, usageDate, err := utcQuotaDay(ctx, tx)
	if err != nil {
		return GuestConsumeResult{}, err
	}
	var plan string
	var limit int
	if err := tx.QueryRow(ctx, `
		SELECT plan, daily_quota_limit FROM guest_quota_policies WHERE channel = $1 FOR SHARE`, input.Channel).Scan(&plan, &limit); err != nil {
		if err == pgx.ErrNoRows {
			return GuestConsumeResult{}, fmt.Errorf("accounts: guest quota policy is missing for channel %q", input.Channel)
		}
		return GuestConsumeResult{}, fmt.Errorf("accounts: read guest quota policy: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO guest_daily_usage (channel, identity_hash, usage_date)
		VALUES ($1, $2, $3)
		ON CONFLICT (channel, identity_hash, usage_date) DO NOTHING`, input.Channel, input.IdentityHash, usageDate); err != nil {
		return GuestConsumeResult{}, fmt.Errorf("accounts: initialize guest daily usage: %w", err)
	}
	var used int
	err = tx.QueryRow(ctx, `
		UPDATE guest_daily_usage
		SET used = used + $4, updated_at = now()
		WHERE channel = $1 AND identity_hash = $2 AND usage_date = $3 AND used + $4 <= $5
		RETURNING used`, input.Channel, input.IdentityHash, usageDate, input.Cost, limit).Scan(&used)
	if err == pgx.ErrNoRows {
		if err := tx.QueryRow(ctx, `
			SELECT used FROM guest_daily_usage WHERE channel = $1 AND identity_hash = $2 AND usage_date = $3`, input.Channel, input.IdentityHash, usageDate).Scan(&used); err != nil {
			return GuestConsumeResult{}, fmt.Errorf("accounts: read exhausted guest quota: %w", err)
		}
		return GuestConsumeResult{Allowed: false, Plan: plan, Used: used, Limit: limit, Remaining: max(0, limit-used), ResetAt: resetAt}, ErrQuotaExceeded
	}
	if err != nil {
		return GuestConsumeResult{}, fmt.Errorf("accounts: charge guest daily quota: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return GuestConsumeResult{}, fmt.Errorf("accounts: commit guest quota consumption: %w", err)
	}
	return GuestConsumeResult{Allowed: true, Plan: plan, Used: used, Limit: limit, Remaining: limit - used, ResetAt: resetAt}, nil
}

func (s *Store) beginQuotaTx(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, fmt.Errorf("accounts: begin quota consumption: %w", err)
	}
	if _, err := tx.Exec(ctx, `SET LOCAL TIME ZONE 'UTC'`); err != nil {
		_ = tx.Rollback(ctx)
		return nil, fmt.Errorf("accounts: set UTC quota timezone: %w", err)
	}
	return tx, nil
}

func (s *Store) consumeTx(ctx context.Context, tx pgx.Tx, input ConsumeInput) (ConsumeResult, error) {
	var status AccountStatus
	var plan Plan
	var limit int
	if err := tx.QueryRow(ctx, `
		SELECT status, plan, daily_quota_limit FROM accounts WHERE id = $1 FOR UPDATE`, input.AccountID).Scan(&status, &plan, &limit); err != nil {
		if err == pgx.ErrNoRows {
			return ConsumeResult{}, ErrAccountNotFound
		}
		return ConsumeResult{}, fmt.Errorf("accounts: lock quota account: %w", err)
	}
	resetAt, usageDate, err := utcQuotaDay(ctx, tx)
	if err != nil {
		return ConsumeResult{}, err
	}
	if statusErr := accountStatusError(status); statusErr != nil {
		return ConsumeResult{Plan: string(plan), Limit: limit, ResetAt: resetAt}, statusErr
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO account_daily_usage (account_id, usage_date)
		VALUES ($1, $2)
		ON CONFLICT (account_id, usage_date) DO NOTHING`, input.AccountID, usageDate); err != nil {
		return ConsumeResult{}, fmt.Errorf("accounts: initialize daily usage: %w", err)
	}
	var used int
	err = tx.QueryRow(ctx, `
		UPDATE account_daily_usage
		SET total_used = total_used + $3,
			web_used = web_used + CASE WHEN $4 = 'web' THEN $3 ELSE 0 END,
			telegram_used = telegram_used + CASE WHEN $4 = 'telegram' THEN $3 ELSE 0 END,
			api_used = api_used + CASE WHEN $4 = 'api' THEN $3 ELSE 0 END,
			updated_at = now()
		WHERE account_id = $1 AND usage_date = $2 AND total_used + $3 <= $5
		RETURNING total_used`, input.AccountID, usageDate, input.Cost, input.Channel, limit).Scan(&used)
	if err == pgx.ErrNoRows {
		if err := tx.QueryRow(ctx, `
			SELECT total_used FROM account_daily_usage WHERE account_id = $1 AND usage_date = $2`, input.AccountID, usageDate).Scan(&used); err != nil {
			return ConsumeResult{}, fmt.Errorf("accounts: read exhausted quota: %w", err)
		}
		return ConsumeResult{Allowed: false, Plan: string(plan), Used: used, Limit: limit, Remaining: max(0, limit-used), ResetAt: resetAt}, ErrQuotaExceeded
	}
	if err != nil {
		return ConsumeResult{}, fmt.Errorf("accounts: charge daily quota: %w", err)
	}
	return ConsumeResult{Allowed: true, Plan: string(plan), Used: used, Limit: limit, Remaining: limit - used, ResetAt: resetAt}, nil
}

func utcQuotaDay(ctx context.Context, tx pgx.Tx) (time.Time, time.Time, error) {
	var usageDate time.Time
	if err := tx.QueryRow(ctx, `SELECT CURRENT_DATE`).Scan(&usageDate); err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("accounts: obtain UTC quota day: %w", err)
	}
	usageDate = usageDate.UTC()
	resetAt := time.Date(usageDate.Year(), usageDate.Month(), usageDate.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
	return resetAt, usageDate, nil
}
