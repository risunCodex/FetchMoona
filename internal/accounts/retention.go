package accounts

import (
	"context"
	"fmt"
	"time"
)

// RetentionBatchOptions configures safety bounds for batch retention sweeps.
type RetentionBatchOptions struct {
	BatchSize int
}

func (o RetentionBatchOptions) withDefaults() RetentionBatchOptions {
	if o.BatchSize <= 0 {
		o.BatchSize = 500
	}
	if o.BatchSize > 5000 {
		o.BatchSize = 5000
	}
	return o
}

// CleanupUsageEventsBatch deletes usage telemetry older than cutoff in bounded batches.
func (s *Store) CleanupUsageEventsBatch(ctx context.Context, cutoff time.Time, opts RetentionBatchOptions) (int64, error) {
	opts = opts.withDefaults()
	tag, err := s.pool.Exec(ctx, `
		WITH doomed AS (
			SELECT id FROM usage_events
			WHERE occurred_at < $1
			LIMIT $2
		)
		DELETE FROM usage_events WHERE id IN (SELECT id FROM doomed)
	`, cutoff, opts.BatchSize)
	if err != nil {
		return 0, fmt.Errorf("accounts: cleanup usage events batch: %w", err)
	}
	return tag.RowsAffected(), nil
}

// CleanupAuditEventsBatch deletes audit events older than cutoff in bounded batches.
func (s *Store) CleanupAuditEventsBatch(ctx context.Context, cutoff time.Time, opts RetentionBatchOptions) (int64, error) {
	opts = opts.withDefaults()
	tag, err := s.pool.Exec(ctx, `
		WITH doomed AS (
			SELECT id FROM audit_events
			WHERE occurred_at < $1
			LIMIT $2
		)
		DELETE FROM audit_events WHERE id IN (SELECT id FROM doomed)
	`, cutoff, opts.BatchSize)
	if err != nil {
		return 0, fmt.Errorf("accounts: cleanup audit events batch: %w", err)
	}
	return tag.RowsAffected(), nil
}

// CleanupGuestUsageBatch deletes guest daily usage older than cutoff in bounded batches.
func (s *Store) CleanupGuestUsageBatch(ctx context.Context, cutoff time.Time, opts RetentionBatchOptions) (int64, error) {
	opts = opts.withDefaults()
	tag, err := s.pool.Exec(ctx, `
		WITH doomed AS (
			SELECT channel, identity_hash, usage_date FROM guest_daily_usage
			WHERE usage_date < $1
			LIMIT $2
		)
		DELETE FROM guest_daily_usage g
		USING doomed d
		WHERE g.channel = d.channel AND g.identity_hash = d.identity_hash AND g.usage_date = d.usage_date
	`, cutoff, opts.BatchSize)
	if err != nil {
		return 0, fmt.Errorf("accounts: cleanup guest usage batch: %w", err)
	}
	return tag.RowsAffected(), nil
}

// CleanupIdempotencyBatch deletes expired idempotency records in bounded batches.
func (s *Store) CleanupIdempotencyBatch(ctx context.Context, cutoff time.Time, opts RetentionBatchOptions) (int64, error) {
	opts = opts.withDefaults()
	tag, err := s.pool.Exec(ctx, `
		WITH doomed AS (
			SELECT hash FROM request_idempotency
			WHERE expires_at < $1
			LIMIT $2
		)
		DELETE FROM request_idempotency WHERE hash IN (SELECT hash FROM doomed)
	`, cutoff, opts.BatchSize)
	if err != nil {
		return 0, fmt.Errorf("accounts: cleanup idempotency batch: %w", err)
	}
	return tag.RowsAffected(), nil
}

// CleanupTelegramUpdatesBatch deletes expired update reservations in bounded batches.
func (s *Store) CleanupTelegramUpdatesBatch(ctx context.Context, cutoff time.Time, opts RetentionBatchOptions) (int64, error) {
	opts = opts.withDefaults()
	tag, err := s.pool.Exec(ctx, `
		WITH doomed AS (
			SELECT update_id FROM telegram_update_reservations
			WHERE expires_at <= $1
			LIMIT $2
		)
		DELETE FROM telegram_update_reservations WHERE update_id IN (SELECT update_id FROM doomed)
	`, cutoff, opts.BatchSize)
	if err != nil {
		return 0, fmt.Errorf("accounts: cleanup telegram update batch: %w", err)
	}
	return tag.RowsAffected(), nil
}

// CleanupRuntimeEventsBatch deletes runtime events older than cutoff in bounded batches.
func (s *Store) CleanupRuntimeEventsBatch(ctx context.Context, cutoff time.Time, opts RetentionBatchOptions) (int64, error) {
	opts = opts.withDefaults()
	tag, err := s.pool.Exec(ctx, `
		WITH doomed AS (
			SELECT id FROM runtime_events
			WHERE occurred_at < $1
			LIMIT $2
		)
		DELETE FROM runtime_events WHERE id IN (SELECT id FROM doomed)
	`, cutoff, opts.BatchSize)
	if err != nil {
		return 0, fmt.Errorf("accounts: cleanup runtime events batch: %w", err)
	}
	return tag.RowsAffected(), nil
}
