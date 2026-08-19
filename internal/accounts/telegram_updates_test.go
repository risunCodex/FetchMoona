package accounts

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// telegramUpdateIsolation opens an isolated schema pool so each test owns
// its own telegram_update_reservations table. It mirrors the existing
// migration-test isolation strategy to keep concurrent tests safe.
func telegramUpdateIsolation(t *testing.T) *Store {
	t.Helper()
	store, closer := openTestStore(t)
	t.Cleanup(closer)
	if _, err := store.pool.Exec(context.Background(), `DELETE FROM telegram_update_reservations`); err != nil {
		t.Fatalf("clear telegram_update_reservations: %v", err)
	}
	return store
}

func TestReserveTelegramUpdateFreshAdmitsProcessing(t *testing.T) {
	store := telegramUpdateIsolation(t)
	ctx := context.Background()

	outcome, err := store.ReserveTelegramUpdate(ctx, 1001, TelegramUpdateMessage, "replica-a", time.Minute)
	if err != nil {
		t.Fatalf("ReserveTelegramUpdate: %v", err)
	}
	if !outcome.Reserved || outcome.Replay || outcome.Reclaimed {
		t.Fatalf("fresh admission outcome = %+v, want Reserved=true", outcome)
	}
	if outcome.State != TelegramUpdateProcessing {
		t.Fatalf("fresh state = %q, want processing", outcome.State)
	}
	if outcome.OperationID == uuid.Nil {
		t.Fatal("fresh operation_id must be non-zero")
	}
	if got := loadUpdateReservation(t, store, 1001); got.State != TelegramUpdateProcessing {
		t.Fatalf("stored state = %q, want processing", got.State)
	}
}

func TestReserveTelegramUpdateDuplicateActiveLeaseIsReplay(t *testing.T) {
	store := telegramUpdateIsolation(t)
	ctx := context.Background()

	first, err := store.ReserveTelegramUpdate(ctx, 2002, TelegramUpdateCallback, "replica-a", 10*time.Minute)
	if err != nil {
		t.Fatalf("first ReserveTelegramUpdate: %v", err)
	}

	second, err := store.ReserveTelegramUpdate(ctx, 2002, TelegramUpdateCallback, "replica-b", 10*time.Minute)
	if err != nil {
		t.Fatalf("second ReserveTelegramUpdate: %v", err)
	}
	if second.Reserved || second.Reclaimed || !second.Replay {
		t.Fatalf("duplicate outcome = %+v, want Replay=true", second)
	}
	if second.OperationID != first.OperationID {
		t.Fatalf("duplicate operation_id = %s, want stable %s", second.OperationID, first.OperationID)
	}
	if second.State != TelegramUpdateProcessing {
		t.Fatalf("duplicate state = %q, want processing", second.State)
	}
}

func TestReserveTelegramUpdateTerminalStateIsReplay(t *testing.T) {
	store := telegramUpdateIsolation(t)
	ctx := context.Background()

	first, err := store.ReserveTelegramUpdate(ctx, 3003, TelegramUpdateMessage, "replica-a", time.Minute)
	if err != nil {
		t.Fatalf("first ReserveTelegramUpdate: %v", err)
	}
	if err := store.CompleteTelegramUpdate(ctx, first.OperationID, "delivered"); err != nil {
		t.Fatalf("CompleteTelegramUpdate: %v", err)
	}

	second, err := store.ReserveTelegramUpdate(ctx, 3003, TelegramUpdateMessage, "replica-b", time.Minute)
	if err != nil {
		t.Fatalf("second ReserveTelegramUpdate: %v", err)
	}
	if second.Reserved || second.Reclaimed || !second.Replay {
		t.Fatalf("completed replay outcome = %+v, want Replay=true", second)
	}
	if second.State != TelegramUpdateCompleted {
		t.Fatalf("completed replay state = %q, want completed", second.State)
	}
	if second.OperationID != first.OperationID {
		t.Fatalf("completed replay must reuse operation_id, got %s want %s", second.OperationID, first.OperationID)
	}
}

func TestReserveTelegramUpdateFailedTerminalIsReplay(t *testing.T) {
	store := telegramUpdateIsolation(t)
	ctx := context.Background()

	first, err := store.ReserveTelegramUpdate(ctx, 3004, TelegramUpdateCallback, "replica-a", time.Minute)
	if err != nil {
		t.Fatalf("first ReserveTelegramUpdate: %v", err)
	}
	if err := store.FailTelegramUpdate(ctx, first.OperationID, "extract_failed"); err != nil {
		t.Fatalf("FailTelegramUpdate: %v", err)
	}

	second, err := store.ReserveTelegramUpdate(ctx, 3004, TelegramUpdateCallback, "replica-b", time.Minute)
	if err != nil {
		t.Fatalf("second ReserveTelegramUpdate: %v", err)
	}
	if !second.Replay || second.State != TelegramUpdateFailed {
		t.Fatalf("failed replay outcome = %+v, want Replay=true state=failed", second)
	}
}

func TestReserveTelegramUpdateReclaimAfterLeaseExpiry(t *testing.T) {
	store := telegramUpdateIsolation(t)
	ctx := context.Background()

	first, err := store.ReserveTelegramUpdate(ctx, 4004, TelegramUpdateMessage, "replica-a", time.Millisecond)
	if err != nil {
		t.Fatalf("first ReserveTelegramUpdate: %v", err)
	}

	// Wait for the lease to expire; the row stays because expires_at is far
	// in the future.
	time.Sleep(20 * time.Millisecond)

	second, err := store.ReserveTelegramUpdate(ctx, 4004, TelegramUpdateMessage, "replica-b", 10*time.Minute)
	if err != nil {
		t.Fatalf("reclaim ReserveTelegramUpdate: %v", err)
	}
	if !second.Reclaimed || second.Reserved || second.Replay {
		t.Fatalf("reclaim outcome = %+v, want Reclaimed=true", second)
	}
	if second.OperationID != first.OperationID {
		t.Fatalf("reclaim must reuse operation_id, got %s want %s", second.OperationID, first.OperationID)
	}
	if second.State != TelegramUpdateProcessing {
		t.Fatalf("reclaim state = %q, want processing", second.State)
	}

	got := loadUpdateReservation(t, store, 4004)
	if got.OwnerInstance != "replica-b" {
		t.Fatalf("after reclaim owner = %q, want replica-b", got.OwnerInstance)
	}
}

func TestReserveTelegramUpdateHardExpiredReservationIsReplaced(t *testing.T) {
	store := telegramUpdateIsolation(t)
	ctx := context.Background()

	// Backdate expires_at into the past so the row is fully expired.
	first, err := store.ReserveTelegramUpdate(ctx, 5005, TelegramUpdateMessage, "replica-a", time.Hour)
	if err != nil {
		t.Fatalf("first ReserveTelegramUpdate: %v", err)
	}
	if _, err := store.pool.Exec(ctx, `
UPDATE telegram_update_reservations
   SET expires_at = now() - INTERVAL '1 second'
 WHERE update_id = $1`, 5005); err != nil {
		t.Fatalf("backdate expires_at: %v", err)
	}

	second, err := store.ReserveTelegramUpdate(ctx, 5005, TelegramUpdateMessage, "replica-b", time.Hour)
	if err != nil {
		t.Fatalf("second ReserveTelegramUpdate: %v", err)
	}
	if !second.Reserved {
		t.Fatalf("hard-expired outcome = %+v, want Reserved=true", second)
	}
	if second.OperationID == first.OperationID {
		t.Fatalf("hard-expired replacement must mint a new operation_id, got %s", second.OperationID)
	}

	got := loadUpdateReservation(t, store, 5005)
	if got.State != TelegramUpdateProcessing {
		t.Fatalf("replacement state = %q, want processing", got.State)
	}
}

func TestReserveTelegramUpdateConcurrentDispatchersHaveOneLeader(t *testing.T) {
	store := telegramUpdateIsolation(t)
	ctx := context.Background()

	const replicas = 8
	type result struct {
		outcome TelegramUpdateReserveOutcome
		err     error
	}
	results := make(chan result, replicas)
	start := make(chan struct{})
	for i := range replicas {
		i := i
		go func() {
			<-start
			out, err := store.ReserveTelegramUpdate(ctx, 6006, TelegramUpdateMessage, "replica", time.Minute)
			results <- result{out, err}
		}()
		// Tiny stagger so concurrent transactions interleave at COMMIT time.
		time.Sleep(time.Microsecond * time.Duration(i+1))
	}
	close(start)

	var leaders int
	var opIDs = map[uuid.UUID]struct{}{}
	for range replicas {
		r := <-results
		if r.err != nil {
			t.Fatalf("concurrent ReserveTelegramUpdate: %v", r.err)
		}
		if r.outcome.Reserved {
			leaders++
		}
		opIDs[r.outcome.OperationID] = struct{}{}
	}
	if leaders != 1 {
		t.Fatalf("leaders = %d, want exactly 1", leaders)
	}
	if len(opIDs) != 1 {
		t.Fatalf("operation_ids seen = %d, want exactly 1", len(opIDs))
	}
}

func TestCompleteTelegramUpdateIsIdempotentOnTerminal(t *testing.T) {
	store := telegramUpdateIsolation(t)
	ctx := context.Background()

	outcome, err := store.ReserveTelegramUpdate(ctx, 7007, TelegramUpdateMessage, "replica-a", time.Minute)
	if err != nil {
		t.Fatalf("ReserveTelegramUpdate: %v", err)
	}
	if err := store.CompleteTelegramUpdate(ctx, outcome.OperationID, "delivered"); err != nil {
		t.Fatalf("first CompleteTelegramUpdate: %v", err)
	}
	if err := store.CompleteTelegramUpdate(ctx, outcome.OperationID, "delivered_again"); err != nil {
		t.Fatalf("second CompleteTelegramUpdate: %v", err)
	}

	got := loadUpdateReservation(t, store, 7007)
	if got.State != TelegramUpdateCompleted {
		t.Fatalf("state after double complete = %q, want completed", got.State)
	}
	if got.OutcomeCode != "delivered" {
		t.Fatalf("outcome_code = %q, want delivered (first write wins)", got.OutcomeCode)
	}
}

func TestFailTelegramUpdateStampsFailureCode(t *testing.T) {
	store := telegramUpdateIsolation(t)
	ctx := context.Background()

	outcome, err := store.ReserveTelegramUpdate(ctx, 8008, TelegramUpdateCallback, "replica-a", time.Minute)
	if err != nil {
		t.Fatalf("ReserveTelegramUpdate: %v", err)
	}
	if err := store.FailTelegramUpdate(ctx, outcome.OperationID, "telegram_oversize"); err != nil {
		t.Fatalf("FailTelegramUpdate: %v", err)
	}

	got := loadUpdateReservation(t, store, 8008)
	if got.State != TelegramUpdateFailed {
		t.Fatalf("state after fail = %q, want failed", got.State)
	}
	if got.OutcomeCode != "telegram_oversize" {
		t.Fatalf("outcome_code = %q, want telegram_oversize", got.OutcomeCode)
	}
	if got.CompletedAt == nil || got.CompletedAt.IsZero() {
		t.Fatal("completed_at must be stamped on failure")
	}
}

func TestCleanupExpiredTelegramUpdatesRemovesOnlyExpired(t *testing.T) {
	store := telegramUpdateIsolation(t)
	ctx := context.Background()

	freshOutcome, err := store.ReserveTelegramUpdate(ctx, 9009, TelegramUpdateMessage, "replica-a", time.Hour)
	if err != nil {
		t.Fatalf("ReserveTelegramUpdate fresh: %v", err)
	}
	expiredOutcome, err := store.ReserveTelegramUpdate(ctx, 9010, TelegramUpdateMessage, "replica-a", time.Hour)
	if err != nil {
		t.Fatalf("ReserveTelegramUpdate expired: %v", err)
	}
	if _, err := store.pool.Exec(ctx, `
UPDATE telegram_update_reservations
   SET expires_at = now() - INTERVAL '5 minutes'
 WHERE update_id = $1`, 9010); err != nil {
		t.Fatalf("backdate expired row: %v", err)
	}

	removed, err := store.CleanupExpiredTelegramUpdates(ctx, time.Now())
	if err != nil {
		t.Fatalf("CleanupExpiredTelegramUpdates: %v", err)
	}
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}

	if _, err := store.LoadTelegramUpdateReservation(ctx, 9009); err != nil {
		t.Fatalf("fresh reservation must remain: %v", err)
	}
	if _, err := store.LoadTelegramUpdateReservation(ctx, 9010); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expired reservation must be deleted, got err=%v", err)
	}
	if freshOutcome.OperationID == expiredOutcome.OperationID {
		t.Fatal("setup invariant: operations must be distinct")
	}
}

func TestReserveTelegramUpdateValidationRejectsBadInput(t *testing.T) {
	store := telegramUpdateIsolation(t)
	ctx := context.Background()

	cases := []struct {
		name      string
		updateID  int64
		kind      TelegramUpdateKind
		owner     string
		leaseTTL  time.Duration
		wantError bool
	}{
		{name: "zero update_id", updateID: 0, kind: TelegramUpdateMessage, owner: "replica-a", wantError: true},
		{name: "negative update_id", updateID: -1, kind: TelegramUpdateMessage, owner: "replica-a", wantError: true},
		{name: "empty owner", updateID: 1, kind: TelegramUpdateMessage, owner: " ", wantError: true},
		{name: "unknown kind", updateID: 1, kind: TelegramUpdateKind("bogus"), owner: "replica-a", wantError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := store.ReserveTelegramUpdate(ctx, tc.updateID, tc.kind, tc.owner, tc.leaseTTL)
			if tc.wantError && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tc.wantError && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func loadUpdateReservation(t *testing.T, store *Store, updateID int64) TelegramUpdateReservation {
	t.Helper()
	res, err := store.LoadTelegramUpdateReservation(context.Background(), updateID)
	if err != nil {
		t.Fatalf("LoadTelegramUpdateReservation(%d): %v", updateID, err)
	}
	return res
}
