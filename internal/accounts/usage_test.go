package accounts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func dbURL(t *testing.T) string {
	t.Helper()
	url := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping database-backed test")
	}
	return url
}

func openTestStore(t *testing.T) (*Store, func()) {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), dbURL(t))
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	store, err := NewStore(pool, Options{TelemetryPepper: "test-pepper", RegistrationAllowed: true})
	if err != nil {
		pool.Close()
		t.Fatalf("create test store: %v", err)
	}
	if err := RunMigrations(context.Background(), pool); err != nil {
		store.Close()
		pool.Close()
		t.Fatalf("migrate test store: %v", err)
	}
	return store, func() {
		store.Close()
		pool.Close()
	}
}

func wipeUserAndUsage(ctx context.Context, t *testing.T, store *Store, userID string) {
	t.Helper()
	_, err := store.pool.Exec(ctx, `DELETE FROM usage_events WHERE user_id = $1`, userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Logf("wipe usage_events: %v", err)
	}
	_, err = store.pool.Exec(ctx, `DELETE FROM user_usage WHERE user_id = $1`, userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Logf("wipe user_usage: %v", err)
	}
	_, err = store.pool.Exec(ctx, `DELETE FROM telegram_identities WHERE user_id = $1`, userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Logf("wipe telegram_identities: %v", err)
	}
	_, err = store.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Logf("wipe users: %v", err)
	}
}

func makeTestUser(ctx context.Context, t *testing.T, store *Store) (User, string) {
	t.Helper()
	email := fmt.Sprintf("test-%d@example.com", time.Now().UnixNano())
	user, err := store.CreateUser(ctx, email, "testuser"+fmt.Sprint(time.Now().UnixNano()), "test-password-hash")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	wipeUserAndUsage(ctx, t, store, user.ID)
	_, err = store.pool.Exec(ctx, `UPDATE users SET plan = 'free', status = 'active', daily_quota_limit = 30 WHERE id = $1`, user.ID)
	if err != nil {
		t.Fatalf("set test user plan/status: %v", err)
	}
	return user, "test-password-hash"
}

// ---- ConsumeAndWriteUsage tests ----

func TestConsumeAndWriteUsagePreTxEventMismatch(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()
	user, _ := makeTestUser(ctx, t, store)

	// Event with different UserID must be rejected before any tx begins.
	event := UsageEvent{
		UserID:    "00000000-0000-0000-0000-000000000000",
		Channel:   ChannelWeb,
		Operation: "extract",
		Cost:      1,
		Outcome:   UsageAllowed,
	}

	_, err := store.ConsumeAndWriteUsage(ctx, ConsumeInput{
		UserID:    user.ID,
		Channel:   ChannelWeb,
		Operation: "extract",
	}, event)
	if err == nil {
		t.Fatal("expected error for mismatched event UserID")
	}
	if !errors.Is(err, ErrTelemetryRequiredField) {
		t.Fatalf("got %v, want ErrTelemetryRequiredField", err)
	}

	// Verify no side-effects — charge must not have happened.
	usage, err := store.GetDailyUsage(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetDailyUsage: %v", err)
	}
	if usage.TotalUsed != 0 {
		t.Fatalf("TotalUsed = %d, want 0 (charge must not have executed)", usage.TotalUsed)
	}
}

func TestConsumeAndWriteUsagePreTxInvalidEventRejected(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()
	user, _ := makeTestUser(ctx, t, store)

	// Event with empty operation must be rejected by validateUsageEvent before tx.
	event := UsageEvent{
		UserID:    user.ID,
		Channel:   ChannelWeb,
		Operation: "",
		Cost:      1,
		Outcome:   UsageAllowed,
	}

	_, err := store.ConsumeAndWriteUsage(ctx, ConsumeInput{
		UserID:    user.ID,
		Channel:   ChannelWeb,
		Operation: "extract",
	}, event)
	if err == nil {
		t.Fatal("expected error for invalid event")
	}

	usage, err := store.GetDailyUsage(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetDailyUsage: %v", err)
	}
	if usage.TotalUsed != 0 {
		t.Fatalf("TotalUsed = %d, want 0 (charge must not have executed)", usage.TotalUsed)
	}
}

func TestConsumeAndWriteUsageAllowedChargeWithEvent(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()
	user, _ := makeTestUser(ctx, t, store)

	ch := ChannelWeb
	event := UsageEvent{
		UserID:    user.ID,
		Channel:   ch,
		Operation: "extract",
		Cost:      1,
		Outcome:   UsageAllowed,
		RequestID: "test-req-123",
	}
	input := ConsumeInput{
		UserID:    user.ID,
		Channel:   ch,
		Operation: "extract",
	}

	result, err := store.ConsumeAndWriteUsage(ctx, input, event)
	if err != nil {
		t.Fatalf("ConsumeAndWriteUsage: %v", err)
	}
	if !result.Allowed {
		t.Fatal("expected allowed")
	}
	if result.Used != 1 {
		t.Fatalf("Used = %d, want 1", result.Used)
	}

	// Verify usage event was persisted.
	page, err := store.ListUsageEvents(ctx, ListUsageEventsInput{UserID: user.ID, Page: 1, PerPage: 10})
	if err != nil {
		t.Fatalf("ListUsageEvents: %v", err)
	}
	if page.Total != 1 {
		t.Fatalf("Total events = %d, want 1", page.Total)
	}
	if len(page.Events) < 1 || page.Events[0].Operation != "extract" {
		t.Fatalf("event operation = %v, want extract", page.Events)
	}

	// Verify usage counters.
	usage, err := store.GetDailyUsage(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetDailyUsage: %v", err)
	}
	if usage.TotalUsed != 1 || usage.WebUsed != 1 {
		t.Fatalf("TotalUsed=%d WebUsed=%d, want 1/1", usage.TotalUsed, usage.WebUsed)
	}
}

// ---- Consume user deny: suspended / banned ----

func TestConsumeSuspendedUser(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()
	user, _ := makeTestUser(ctx, t, store)

	// Suspend the user
	if err := store.SetUserStatus(ctx, user.ID, UserSuspended, AuditEvent{ActorKind: "system", Reason: "test"}); err != nil {
		t.Fatalf("SetUserStatus suspended: %v", err)
	}

	_, err := store.Consume(ctx, ConsumeInput{
		UserID:    user.ID,
		Channel:   ChannelWeb,
		Operation: "extract",
	})
	if err == nil {
		t.Fatal("expected error for suspended user")
	}
	if !errors.Is(err, ErrUserSuspended) {
		t.Fatalf("got %v, want ErrUserSuspended", err)
	}
}

func TestConsumeBannedUser(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()
	user, _ := makeTestUser(ctx, t, store)

	if err := store.SetUserStatus(ctx, user.ID, UserBanned, AuditEvent{ActorKind: "system", Reason: "test"}); err != nil {
		t.Fatalf("SetUserStatus banned: %v", err)
	}

	_, err := store.Consume(ctx, ConsumeInput{
		UserID:    user.ID,
		Channel:   ChannelWeb,
		Operation: "extract",
	})
	if err == nil {
		t.Fatal("expected error for banned user")
	}
	if !errors.Is(err, ErrUserBanned) {
		t.Fatalf("got %v, want ErrUserBanned", err)
	}
}

// ---- Consume quota exceeded ----

func TestConsumeQuotaExceeded(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()
	user, _ := makeTestUser(ctx, t, store)

	// First charge: allowed
	_, err := store.Consume(ctx, ConsumeInput{UserID: user.ID, Channel: ChannelWeb, Operation: "extract"})
	if err != nil {
		t.Fatalf("first Consume: %v", err)
	}

	// Set limit to 1 so next charge exceeds.
	_, err = store.pool.Exec(ctx, `UPDATE users SET daily_quota_limit = 1 WHERE id = $1`, user.ID)
	if err != nil {
		t.Fatalf("set quota limit: %v", err)
	}

	_, err = store.Consume(ctx, ConsumeInput{UserID: user.ID, Channel: ChannelWeb, Operation: "extract"})
	if err == nil {
		t.Fatal("expected ErrQuotaExceeded")
	}
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("got %v, want ErrQuotaExceeded", err)
	}
}

// ---- Guest consume ----

func TestConsumeGuestAllowed(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()
	identityHash := HashCredential(fmt.Sprintf("web:test-guest-%d", time.Now().UnixNano()))

	result, err := store.ConsumeGuest(ctx, GuestConsumeInput{
		Channel:      ChannelWeb,
		IdentityHash: identityHash,
		Operation:    "extract",
	})
	if err != nil {
		t.Fatalf("ConsumeGuest: %v", err)
	}
	if !result.Allowed {
		t.Fatal("expected allowed")
	}
	if result.Used != 1 || result.Limit != GuestQuotaLimit {
		t.Fatalf("Used=%d Limit=%d, want 1/%d", result.Used, result.Limit, GuestQuotaLimit)
	}
}

func TestConsumeGuestExceeded(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()
	identityHash := HashCredential(fmt.Sprintf("web:test-guest-exceed-%d", time.Now().UnixNano()))

	// Consume up to and including the limit.
	for i := 0; i < GuestQuotaLimit; i++ {
		result, err := store.ConsumeGuest(ctx, GuestConsumeInput{
			Channel:      ChannelWeb,
			IdentityHash: identityHash,
			Operation:    "extract",
		})
		if err != nil {
			t.Fatalf("ConsumeGuest allowed call %d: %v", i, err)
		}
		if !result.Allowed {
			t.Fatalf("call %d denied prematurely", i)
		}
	}

	// Next call must be denied.
	result, err := store.ConsumeGuest(ctx, GuestConsumeInput{
		Channel:      ChannelWeb,
		IdentityHash: identityHash,
		Operation:    "extract",
	})
	if err == nil {
		t.Fatal("expected ErrQuotaExceeded")
	}
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("got %v, want ErrQuotaExceeded", err)
	}
	if result.Allowed {
		t.Fatal("expected denied")
	}
	if result.Used != GuestQuotaLimit {
		t.Fatalf("Used = %d, want %d", result.Used, GuestQuotaLimit)
	}
}

// ---- ConsumeAndWriteUsage rollback semantics ----
// We can't easily force the event write to fail after a successful charge in
// the same tx, but we verify:
// 1. Pre-tx validation rejects mismatched events (no side effects)
// 2. Allowed charge + event succeeds atomically (both persisted)
// Test 1 is covered by TestConsumeAndWriteUsagePreTxEventMismatch above.

// ---- GuestConsume two different identities on same channel don't collide ----

func TestConsumeGuestIndependentIdentities(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()
	h1 := HashCredential(fmt.Sprintf("web:guest-a-%d", time.Now().UnixNano()))
	h2 := HashCredential(fmt.Sprintf("web:guest-b-%d", time.Now().UnixNano()))

	// Both should get their own quota.
	for range 3 {
		_, err := store.ConsumeGuest(ctx, GuestConsumeInput{Channel: ChannelWeb, IdentityHash: h1, Operation: "extract"})
		if err != nil {
			t.Fatalf("guest A consume: %v", err)
		}
	}
	for range 3 {
		_, err := store.ConsumeGuest(ctx, GuestConsumeInput{Channel: ChannelWeb, IdentityHash: h2, Operation: "extract"})
		if err != nil {
			t.Fatalf("guest B consume: %v", err)
		}
	}

	usage1, err := store.GetGuestDailyUsage(ctx, ChannelWeb, h1)
	if err != nil {
		t.Fatalf("GetGuestDailyUsage A: %v", err)
	}
	usage2, err := store.GetGuestDailyUsage(ctx, ChannelWeb, h2)
	if err != nil {
		t.Fatalf("GetGuestDailyUsage B: %v", err)
	}
	if usage1.Used != 3 {
		t.Fatalf("guest A used=%d, want 3", usage1.Used)
	}
	if usage2.Used != 3 {
		t.Fatalf("guest B used=%d, want 3", usage2.Used)
	}
}

// ---- Concurrency: parallel Consume must not oversell ----

func TestConsumeConcurrentNoOversell(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()
	user, _ := makeTestUser(ctx, t, store)

	// Set limit to exactly 25 concurrent attempts.
	limit := 25
	_, err := store.pool.Exec(ctx, `UPDATE users SET daily_quota_limit = $1 WHERE id = $2`, limit, user.ID)
	if err != nil {
		t.Fatalf("set quota limit: %v", err)
	}

	var wg sync.WaitGroup
	results := make(chan error, limit*2) // 2x so we can check overshoot

	workers := limit * 2
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := store.Consume(ctx, ConsumeInput{
				UserID:    user.ID,
				Channel:   ChannelWeb,
				Operation: "extract",
			})
			results <- err
		}()
	}
	wg.Wait()
	close(results)

	allowed := 0
	exceeded := 0
	for err := range results {
		if err == nil {
			allowed++
		} else if errors.Is(err, ErrQuotaExceeded) {
			exceeded++
		} else {
			t.Errorf("unexpected error: %v", err)
		}
	}

	if allowed != limit {
		t.Errorf("allowed=%d, want exactly %d (oversell or undersell)", allowed, limit)
	}

	// Verify PostgreSQL reflects exactly limit.
	usage, err := store.GetDailyUsage(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetDailyUsage: %v", err)
	}
	if usage.TotalUsed != limit {
		t.Fatalf("TotalUsed=%d, want exact limit %d", usage.TotalUsed, limit)
	}
}

// ---- Concurrent guest ----

func TestConsumeGuestConcurrentNoOversell(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()
	identityHash := HashCredential(fmt.Sprintf("web:concurrent-guest-%d", time.Now().UnixNano()))

	var wg sync.WaitGroup
	results := make(chan error, GuestWebQuota*3)

	workers := GuestWebQuota * 3
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := store.ConsumeGuest(ctx, GuestConsumeInput{
				Channel:      ChannelWeb,
				IdentityHash: identityHash,
				Operation:    "extract",
			})
			results <- err
		}()
	}
	wg.Wait()
	close(results)

	allowed := 0
	exceeded := 0
	for err := range results {
		if err == nil {
			allowed++
		} else if errors.Is(err, ErrQuotaExceeded) {
			exceeded++
		} else {
			t.Errorf("unexpected error: %v", err)
		}
	}

	if allowed != GuestWebQuota {
		t.Errorf("allowed=%d, want exactly %d", allowed, GuestWebQuota)
	}

	usage, err := store.GetGuestDailyUsage(ctx, ChannelWeb, identityHash)
	if err != nil {
		t.Fatalf("GetGuestDailyUsage: %v", err)
	}
	if usage.Used != GuestWebQuota {
		t.Fatalf("Used=%d, want exact limit %d", usage.Used, GuestWebQuota)
	}
}
