package accounts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"
)

// IdempotencyState is the finite state of a request-idempotency reservation.
type IdempotencyState string

const (
	IdempotencyPending   IdempotencyState = "pending"
	IdempotencyCompleted IdempotencyState = "completed"
	IdempotencyFailed    IdempotencyState = "failed"
)

// IdempotencyReservation is the result of attempting to reserve a request.
// It tells the caller whether this request is the leader (and should start the
// engine work) or a replay (and should return the stored result).
type IdempotencyReservation struct {
	// Reserved is true when this caller owns the reservation and must start work.
	Reserved bool
	// Replay is true when an existing reservation with the same hash exists.
	Replay bool
	// TaskID is the stored task ID for a completed replay, if any.
	TaskID string
	// ResponseJSON is the stored safe response body for a completed replay.
	ResponseJSON string
	// Status is the current stored state.
	Status IdempotencyState
}

// IdempotencyStore persists request-idempotency reservations for web/API/Telegram
// task starts. It deliberately never stores raw idempotency keys, API keys, URLs,
// cookies, or request bodies — only hashes and the safe resulting task ID.
type IdempotencyStore interface {
	// Reservation     the request hash. If a completed reservation exists,
	// it is returned as a replay with the stored task ID.
	ReserveIdempotency(ctx context.Context, hash, operationClass, principalHash, ownerInstanceID string, ttl time.Duration) (IdempotencyReservation, error)
	// CompleteIdempotency marks a reservation completed with its task ID.
	CompleteIdempotency(ctx context.Context, hash, taskID, responseJSON string) error
	// FailIdempotency marks a reservation failed so the caller can retry after a lease expiry.
	FailIdempotency(ctx context.Context, hash, failureCode string) error
	// CleanupIdempotency deletes expired reservations and returns the count removed.
	CleanupIdempotency(ctx context.Context, cutoff time.Time) (int64, error)
}

// IdempotencyHash returns the 64-char hex SHA-256 of a canonical request identity.
func IdempotencyHash(principalFingerprint, operation, requestFingerprint string) string {
	sum := sha256.Sum256([]byte(principalFingerprint + ":" + operation + ":" + requestFingerprint))
	return hex.EncodeToString(sum[:])
}

// ReserveIdempotency atomically inserts a pending reservation if one does not
// exist for the hash. On duplicate it returns the stored state as a replay.
// It is concurrency-safe across replicas because it relies on PK insert conflict
// resolution and does not hold a user-scoped lock.
func (s *Store) ReserveIdempotency(ctx context.Context, hash, operationClass, principalHash, ownerInstanceID string, ttl time.Duration) (IdempotencyReservation, error) {
	if len(hash) != 64 || hash != sanitizeHashField(hash) {
		return IdempotencyReservation{}, fmt.Errorf("accounts: idempotency hash must be a 64-hex canonical value")
	}
	if operationClass == "" || principalHash == "" || ownerInstanceID == "" {
		return IdempotencyReservation{}, fmt.Errorf("accounts: idempotency reservation requires operation, principal, and owner instance")
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}

	now := time.Now().UTC()
	expiresAt := now.Add(ttl)

	_, err := s.pool.Exec(ctx, `
INSERT INTO request_idempotency (
    idempotency_hash, operation_class, principal_hash, request_hash,
    task_status, owner_instance_id, created_at, reserved_at, expires_at, lease_expires_at
) VALUES ($1, $2, $3, $4, 'pending', $5, $6, $7, $8, $9)
ON CONFLICT (idempotency_hash) DO NOTHING`,
		hash, operationClass, principalHash, hash,
		ownerInstanceID, now, now, expiresAt, now,
	)
	if err != nil {
		return IdempotencyReservation{}, fmt.Errorf("accounts: reserve idempotency: %w", err)
	}

	// Check whether we created it or hit an existing replay.
	var count int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM request_idempotency WHERE idempotency_hash = $1`,
		hash,
	).Scan(&count); err != nil {
		return IdempotencyReservation{}, fmt.Errorf("accounts: read idempotency: %w", err)
	}

	// If the existing row was just created by us it is reserved. Otherwise the
	// original leader owns it. Because we used ON CONFLICT DO NOTHING, a second
	// caller that conflicts is a replay of a previously created reservation.
	res := IdempotencyReservation{Status: IdempotencyPending}
	if count == 1 {
		res.Reserved = true
		return res, nil
	}

	// Existing row: load stored outcome.
	var taskID *string
	var status string
	var responseJSON *string
	if err := s.pool.QueryRow(ctx, `
		SELECT task_id, status, response_json FROM request_idempotency WHERE idempotency_hash = $1`,
		hash,
	).Scan(&taskID, &status, &responseJSON); err != nil {
		return IdempotencyReservation{}, fmt.Errorf("accounts: read idempotency replay: %w", err)
	}
	res.Replay = true
	res.Status = IdempotencyState(status)
	if taskID != nil {
		res.TaskID = *taskID
	}
	if responseJSON != nil {
		res.ResponseJSON = *responseJSON
	}
	return res, nil
}

// CompleteIdempotency marks a reservation completed with its resulting task ID
// and a safe response body. It only transitions a `pending` row so a terminal
// replay is never overwritten.
func (s *Store) CompleteIdempotency(ctx context.Context, hash, taskID, responseJSON string) error {
	if len(hash) != 64 || hash != sanitizeHashField(hash) {
		return fmt.Errorf("accounts: idempotency hash must be a 64-hex canonical value")
	}
	if taskID == "" {
		return fmt.Errorf("accounts: idempotency completion requires a task ID")
	}
	_, err := s.pool.Exec(ctx, `
UPDATE request_idempotency
   SET task_status = 'completed',
       task_id = $2,
       response_json = $3,
       completed_at = now(),
       lease_expires_at = now()
 WHERE idempotency_hash = $1
   AND task_status = 'pending'`,
		hash, taskID, responseJSON,
	)
	if err != nil {
		return fmt.Errorf("accounts: complete idempotency: %w", err)
	}
	return nil
}

// FailIdempotency marks a pending reservation as failed so that a completed
// replay is never returned for a job that did not produce a usable task. The
// hash can then be reclaimed once its lease expires.
func (s *Store) FailIdempotency(ctx context.Context, hash, failureCode string) error {
	if len(hash) != 64 || hash != sanitizeHashField(hash) {
		return fmt.Errorf("accounts: idempotency hash must be a 64-hex canonical value")
	}
	_, err := s.pool.Exec(ctx, `
UPDATE request_idempotency
   SET task_status = 'failed',
       task_id = NULL,
       response_json = NULL,
       completed_at = now(),
       lease_expires_at = now()
 WHERE idempotency_hash = $1
   AND task_status = 'pending'`,
		hash,
	)
	if err != nil {
		return fmt.Errorf("accounts: fail idempotency: %w", err)
	}
	return nil
}

// CleanupIdempotency deletes reservations that expired before the cutoff and
// returns the number of rows removed.
func (s *Store) CleanupIdempotency(ctx context.Context, cutoff time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
DELETE FROM request_idempotency WHERE expires_at < $1`,
		cutoff,
	)
	if err != nil {
		return 0, fmt.Errorf("accounts: cleanup idempotency: %w", err)
	}
	return tag.RowsAffected(), nil
}

func sanitizeHashField(v string) string {
	if len(v) != 64 {
		return ""
	}
	for i := range v {
		c := v[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return ""
		}
	}
	return v
}
