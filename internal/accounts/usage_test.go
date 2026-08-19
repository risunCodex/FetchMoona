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
	page, err := store.ListUsageEvents(ctx, ListUsageEventsInput{UserID: user.ID, PerPage: 10})
	if err != nil {
		t.Fatalf("ListUsageEvents: %v", err)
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

// ---- UTC calendar-day semantics ----

func TestUtcUsageDateReturnsMidnightAndReset(t *testing.T) {
	now := time.Date(2026, time.August, 19, 14, 32, 17, 0, time.FixedZone("WIB", 7*3600))
	date, resetAt := utcUsageDate(now)
	if got, want := date.Format(time.RFC3339), "2026-08-19T00:00:00Z"; got != want {
		t.Errorf("date = %s, want %s", got, want)
	}
	if got, want := resetAt.Format(time.RFC3339), "2026-08-20T00:00:00Z"; got != want {
		t.Errorf("resetAt = %s, want %s", got, want)
	}
}

func TestConsumeUTCDateRow(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()
	user, _ := makeTestUser(ctx, t, store)

	if _, err := store.Consume(ctx, ConsumeInput{UserID: user.ID, Channel: ChannelWeb, Operation: "extract"}); err != nil {
		t.Fatalf("Consume: %v", err)
	}

	var date time.Time
	if err := store.pool.QueryRow(ctx, "SELECT usage_date FROM user_usage WHERE user_id = $1", user.ID).Scan(&date); err != nil {
		t.Fatalf("read usage_date: %v", err)
	}
	now := time.Now().UTC()
	if date.Year() != now.Year() || date.Month() != now.Month() || date.Day() != now.Day() {
		t.Errorf("usage_date = %s, want today UTC date", date.Format(time.RFC3339))
	}
}

func TestGetDailyUsageResetAtIsMidnightUTC(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()
	user, _ := makeTestUser(ctx, t, store)

	if _, err := store.Consume(ctx, ConsumeInput{UserID: user.ID, Channel: ChannelWeb, Operation: "extract"}); err != nil {
		t.Fatalf("Consume: %v", err)
	}
	usage, err := store.GetDailyUsage(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetDailyUsage: %v", err)
	}
	if usage.ResetAt.Location().String() != "UTC" {
		t.Errorf("ResetAt location = %s, want UTC", usage.ResetAt.Location())
	}
	if usage.ResetAt.Hour() != 0 || usage.ResetAt.Minute() != 0 || usage.ResetAt.Second() != 0 {
		t.Errorf("ResetAt = %s, want 00:00:00 UTC", usage.ResetAt.Format(time.RFC3339))
	}
}

func TestConsumeAcrossUTCDateReset(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()
	user, _ := makeTestUser(ctx, t, store)

	if _, err := store.pool.Exec(ctx, `INSERT INTO user_usage (user_id, web_used, telegram_used, api_used, usage_date) VALUES ($1, 12, 0, 0, (now() AT TIME ZONE 'UTC')::date - 1)`, user.ID); err != nil {
		t.Fatalf("seed previous-day usage: %v", err)
	}

	if _, err := store.Consume(ctx, ConsumeInput{UserID: user.ID, Channel: ChannelWeb, Operation: "extract"}); err != nil {
		t.Fatalf("Consume after midnight reset: %v", err)
	}
	usage, err := store.GetDailyUsage(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetDailyUsage: %v", err)
	}
	if usage.TotalUsed != 1 {
		t.Errorf("TotalUsed = %d, want 1 (previous-day usage must reset)", usage.TotalUsed)
	}
}

func TestMigrationBackfillsUsageDateAndZerosLegacyCounters(t *testing.T) {
	pool := openMigrationTestPool(t)
	ctx := context.Background()
	migrations := embeddedMigrationsForTest(t)
	if len(migrations) < 1 {
		t.Fatalf("no embedded migrations")
	}
	if _, err := pool.Exec(ctx, migrations[0].sql, pgx.QueryExecModeSimpleProtocol); err != nil {
		t.Fatalf("apply baseline: %v", err)
	}

	const userID = "00000000-0000-0000-0000-000000000140"
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, email, username, password_hash) VALUES ($1, 'utc-mig@example.com', 'utc_mig', 'sentinel-hash')`, userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO user_usage (user_id, web_used, telegram_used, api_used, window_start) VALUES ($1, 4, 2, 1, now() - INTERVAL '2 hours')`, userID); err != nil {
		t.Fatalf("seed user_usage: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO guest_usage (channel, identity_hash, used, window_start) VALUES ('web', repeat('a', 64), 3, now() - INTERVAL '2 hours')`); err != nil {
		t.Fatalf("seed guest_usage: %v", err)
	}

	if err := RunMigrations(ctx, pool); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}

	var webUsed, telegramUsed, apiUsed int
	var usageDate time.Time
	if err := pool.QueryRow(ctx, `SELECT web_used, telegram_used, api_used, usage_date FROM user_usage WHERE user_id = $1`, userID).Scan(&webUsed, &telegramUsed, &apiUsed, &usageDate); err != nil {
		t.Fatalf("read user_usage: %v", err)
	}
	if webUsed != 0 || telegramUsed != 0 || apiUsed != 0 {
		t.Errorf("legacy counters not zeroed: web=%d telegram=%d api=%d", webUsed, telegramUsed, apiUsed)
	}
	if usageDate.IsZero() {
		t.Error("usage_date not backfilled")
	}

	var guestUsed int
	if err := pool.QueryRow(ctx, "SELECT used FROM guest_usage").Scan(&guestUsed); err != nil {
		t.Fatalf("read guest_usage: %v", err)
	}
	if guestUsed != 0 {
		t.Errorf("legacy guest counter not zeroed: used=%d", guestUsed)
	}
}

func TestConsumeUTCDateConcurrentNoOversellAcrossDayBoundary(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()
	user, _ := makeTestUser(ctx, t, store)

	if _, err := store.pool.Exec(ctx, `INSERT INTO user_usage (user_id, web_used, telegram_used, api_used, usage_date) VALUES ($1, $2, 0, 0, (now() AT TIME ZONE 'UTC')::date - 1) ON CONFLICT (user_id) DO UPDATE SET web_used = EXCLUDED.web_used, usage_date = EXCLUDED.usage_date`, user.ID, 25); err != nil {
		t.Fatalf("seed previous-day usage: %v", err)
	}

	limit := 25
	var wg sync.WaitGroup
	results := make(chan error, limit*2)
	for i := 0; i < limit; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := store.Consume(ctx, ConsumeInput{UserID: user.ID, Channel: ChannelWeb, Operation: "extract"})
			results <- err
		}()
	}
	wg.Wait()
	close(results)

	allowed := 0
	for err := range results {
		if err == nil {
			allowed++
		} else if !errors.Is(err, ErrQuotaExceeded) {
			t.Errorf("unexpected error: %v", err)
		}
	}
	if allowed != limit {
		t.Errorf("allowed=%d, want %d (counter must reset atomically)", allowed, limit)
	}
	usage, err := store.GetDailyUsage(ctx, user.ID)
	if err != nil {
		t.Fatalf("GetDailyUsage: %v", err)
	}
	if usage.TotalUsed != limit {
		t.Errorf("TotalUsed=%d, want %d", usage.TotalUsed, limit)
	}
}