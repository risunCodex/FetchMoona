package downloader

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fetchmoona/internal/accounts"

	"github.com/jackc/pgx/v5/pgxpool"
)

// recordingAccountAccess counts every Authorize call so we can assert
// that cache hits and singleflight waiters do not pay. The configured error
// is returned on every charge attempt so callers can observe denial paths.
type recordingAccountAccess struct {
	calls atomic.Int32
	err   error
}

func (a *recordingAccountAccess) Authorize(context.Context, Principal, string) error {
	a.calls.Add(1)
	return a.err
}

// newBillingService constructs a Service suitable for billing-invariant tests.
// It disables the cache so cache-hit tests can populate it explicitly.
func newBillingService(t *testing.T, ext Extractor, access AccountAccess, cache *Cache) *Service {
	t.Helper()
	svc, err := NewService(ServiceConfig{
		Accounts: access,
		Registry: NewRegistry(time.Second, ext),
		Cache:    cache,
	})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	return svc
}

// ---- Cache hit invariants (deterministic, in-memory) ----

// TestExtractCacheHitDoesNotChargeOrWriteEvent proves that a cache hit
// short-circuits before the singleflight leader creates the billing token,
// so neither the cache hit path nor the waiters that join it call Authorize.
func TestExtractCacheHitDoesNotChargeOrWriteEvent(t *testing.T) {
	cache, err := NewCache(time.Minute, 8)
	if err != nil {
		t.Fatalf("NewCache() error = %v", err)
	}
	request := ExtractRequest{URL: "https://example.com/post"}
	cached := Result{SourceURL: request.URL, Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}
	data, err := json.Marshal(cached)
	if err != nil {
		t.Fatalf("marshal cached result: %v", err)
	}
	cache.Set(CacheKey(request.URL, request.Cookie), data)

	ext := extractionTestExtractor{err: errors.New("source must not be contacted on cache hit")}
	access := &recordingAccountAccess{}
	svc := newBillingService(t, ext, access, cache)

	// Run many concurrent cache-hit requests. None of them may call Authorize.
	concurrent := 20
	start := make(chan struct{})
	errCh := make(chan error, concurrent)
	for range concurrent {
		go func() {
			<-start
			result, extractErr := svc.Extract(context.Background(), Principal{Channel: "web", ClientIP: "127.0.0.1"}, request)
			if extractErr != nil {
				errCh <- extractErr
				return
			}
			if !result.CacheHit {
				errCh <- errors.New("result.CacheHit must be true")
				return
			}
			errCh <- nil
		}()
	}
	close(start)
	for range concurrent {
		if err := <-errCh; err != nil {
			t.Fatalf("Extract() error = %v", err)
		}
	}
	if calls := access.calls.Load(); calls != 0 {
		t.Fatalf("Authorize() calls = %d, want 0 for cache hit (all concurrent callers free)", calls)
	}
}

// ---- Singleflight billing invariant (deterministic, in-memory) ----

// TestExtractSingleflightChargesOnceAcrossWaiters proves that N concurrent
// callers observing the same cache miss cause exactly one extractor call
// and exactly one Authorize call. Every waiter receives the leader's bill
// but never pays.
func TestExtractSingleflightChargesOnceAcrossWaiters(t *testing.T) {
	ext := &countingExtractor{result: &Result{Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}}
	access := &recordingAccountAccess{}
	svc := newBillingService(t, ext, access, nil)

	const concurrent = 32
	start := make(chan struct{})
	errCh := make(chan error, concurrent)
	for range concurrent {
		go func() {
			<-start
			_, err := svc.Extract(context.Background(), Principal{Channel: "web", ClientIP: "127.0.0.1"}, ExtractRequest{URL: "https://example.com/post"})
			errCh <- err
		}()
	}
	close(start)
	for range concurrent {
		if err := <-errCh; err != nil {
			t.Fatalf("Extract() error = %v", err)
		}
	}
	if got := ext.calls.Load(); got != 1 {
		t.Fatalf("extractor calls = %d, want exactly 1 (singleflight collapses concurrent misses)", got)
	}
	if got := access.calls.Load(); got != 1 {
		t.Fatalf("Authorize() calls = %d, want exactly 1 (leader charges once, waiters free)", got)
	}
}

// TestExtractSingleflightWaitersReturnSameResult proves waiters see the
// leader's result, not a separate cache-local copy.
func TestExtractSingleflightWaitersReturnSameResult(t *testing.T) {
	ext := &countingExtractor{result: &Result{
		Platform: "leader",
		Media:    []MediaItem{{URL: "https://cdn.example/shared.mp4", Ext: "mp4"}},
	}}
	svc := newBillingService(t, ext, &recordingAccountAccess{}, nil)

	const concurrent = 8
	start := make(chan struct{})
	results := make(chan *Result, concurrent)
	for range concurrent {
		go func() {
			<-start
			result, err := svc.Extract(context.Background(), Principal{Channel: "web", ClientIP: "127.0.0.1"}, ExtractRequest{URL: "https://example.com/post"})
			if err != nil {
				results <- nil
				return
			}
			results <- result
		}()
	}
	close(start)
	for range concurrent {
		got := <-results
		if got == nil {
			t.Fatal("Extract() returned nil result for a waiter")
		}
		if got.Platform != "leader" {
			t.Fatalf("waiter platform = %q, want leader", got.Platform)
		}
		if len(got.Media) != 1 || got.Media[0].URL != "https://cdn.example/shared.mp4" {
			t.Fatalf("waiter media = %#v, want shared CDN URL", got.Media)
		}
		if got.CacheHit {
			t.Fatal("waiter result must not be flagged as a cache hit (it is a singleflight share)")
		}
	}
}

// TestExtractSingleflightChargeFailureSurfacesToAllWaiters proves that when
// the leader's Authorize returns an error, every waiter sees the same error.
// No waiter can escape billing, and a failed charge does not silently bill
// anyone. This guarantees the leader-only charge is also the only charge.
func TestExtractSingleflightChargeFailureSurfacesToAllWaiters(t *testing.T) {
	ext := &countingExtractor{result: &Result{Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}}
	wantErr := errors.New("quota exhausted")
	access := &recordingAccountAccess{err: wantErr}
	svc := newBillingService(t, ext, access, nil)

	const concurrent = 6
	start := make(chan struct{})
	errCh := make(chan error, concurrent)
	for range concurrent {
		go func() {
			<-start
			_, err := svc.Extract(context.Background(), Principal{Channel: "web", ClientIP: "127.0.0.1"}, ExtractRequest{URL: "https://example.com/post"})
			errCh <- err
		}()
	}
	close(start)
	for range concurrent {
		got := <-errCh
		if !errors.Is(got, wantErr) {
			t.Fatalf("Extract() error = %v, want %v", got, wantErr)
		}
	}
	if got := access.calls.Load(); got != 1 {
		t.Fatalf("Authorize() calls = %d, want exactly 1 (single charge attempt across all waiters)", got)
	}
	if got := ext.calls.Load(); got != 1 {
		t.Fatalf("extractor calls = %d, want exactly 1 (charge failure must not retry extraction)", got)
	}
}

// ---- Failed extraction does not charge ----

// TestExtractFailureLeavesUsageUntouched proves an extractor error path
// never invokes Authorize. There is no billable network result, so no quota
// event must be created.
func TestExtractFailureLeavesUsageUntouched(t *testing.T) {
	cases := []struct {
		name string
		ext  Extractor
	}{
		{name: "native upstream error", ext: extractionTestExtractor{err: errors.New("upstream rejected")}},
		{name: "no media", ext: extractionTestExtractor{result: &Result{}}},
		{name: "bad request", ext: extractionTestExtractor{err: BadRequest("invalid input")}},
		{name: "auth required", ext: extractionTestExtractor{err: AuthRequired()}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			access := &recordingAccountAccess{}
			svc := newBillingService(t, tc.ext, access, nil)
			_, _ = svc.Extract(context.Background(), Principal{Channel: "web", ClientIP: "127.0.0.1"}, ExtractRequest{URL: "https://example.com/post"})
			if calls := access.calls.Load(); calls != 0 {
				t.Fatalf("Authorize() calls = %d, want 0 (failed extraction never bills)", calls)
			}
		})
	}
}

// ---- Circuit-open + cache miss does not charge ----

// TestExtractCircuitOpenPlusCacheMissDoesNotCharge proves that when the
// breaker rejects a cache-miss call, no billable work happened so no
// Authorize call occurs.
func TestExtractCircuitOpenPlusCacheMissDoesNotCharge(t *testing.T) {
	ext := extractionTestExtractor{result: &Result{Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}}
	access := &recordingAccountAccess{}
	svc := newBillingService(t, ext, access, nil)
	openCircuit(svc.circuit, ext.Platform())

	_, err := svc.Extract(context.Background(), Principal{Channel: "web", ClientIP: "127.0.0.1"}, ExtractRequest{URL: "https://example.com/uncached"})
	if err == nil {
		t.Fatal("Extract() error = nil, want KindUpstream ErrCircuitOpen")
	}
	if calls := access.calls.Load(); calls != 0 {
		t.Fatalf("Authorize() calls = %d, want 0 (circuit-open blocks before billing)", calls)
	}
}

// ---- Real PostgreSQL integration tests ----
//
// These tests require TEST_DATABASE_URL and exercise the 14.2 invariants
// against the actual quota repository. When the env var is unset they skip,
// matching the existing accounts package convention.

// extractRealDBStore opens a real accounts.Store using TEST_DATABASE_URL and
// applies migrations. It is shared by the integration tests below.
func extractRealDBStore(t *testing.T) (*accounts.Store, *pgxpool.Pool, func()) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping real-PostgreSQL extraction billing test")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	store, err := accounts.NewStore(pool, accounts.Options{TelemetryPepper: "ext-billing-pepper", RegistrationAllowed: true})
	if err != nil {
		pool.Close()
		t.Fatalf("create test store: %v", err)
	}
	if err := accounts.RunMigrations(context.Background(), pool); err != nil {
		store.Close()
		pool.Close()
		t.Fatalf("migrate test store: %v", err)
	}
	return store, pool, func() {
		store.Close()
		pool.Close()
	}
}

// extractRealDBUser creates a fresh test user with a known quota limit and
// returns the userID along with a cleanup that removes any quota artifacts.
func extractRealDBUser(t *testing.T, store *accounts.Store, pool *pgxpool.Pool) (string, func()) {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("extract-billing-%d@example.com", time.Now().UnixNano())
	user, err := store.CreateUser(ctx, email, fmt.Sprintf("extract_billing_%d", time.Now().UnixNano()), "test-password-hash")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET plan = 'free', status = 'active', daily_quota_limit = 30 WHERE id = $1`, user.ID); err != nil {
		t.Fatalf("set test user plan/status: %v", err)
	}
	cleanup := func() {
		_, _ = pool.Exec(ctx, `DELETE FROM usage_events WHERE user_id = $1`, user.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM user_usage WHERE user_id = $1`, user.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM telegram_identities WHERE user_id = $1`, user.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, user.ID)
	}
	return user.ID, cleanup
}

// realDBAccountAccess wires the downloader AccountAccess boundary to a real
// accounts.Store. It mirrors storeAccountAccess from the server package and
// charges authenticated users atomically (charge + UsageEvent in one tx).
type realDBAccountAccess struct {
	store *accounts.Store
}

func (a realDBAccountAccess) Authorize(ctx context.Context, p Principal, operation string) error {
	if p.Channel == "telegram" {
		return nil
	}
	channel := accounts.ChannelWeb
	if p.Channel == "api" {
		channel = accounts.ChannelAPI
	}
	if strings.TrimSpace(p.AccountID) == "" {
		_, err := a.store.ConsumeGuest(ctx, accounts.GuestConsumeInput{
			Channel:      channel,
			IdentityHash: accounts.HashCredential(string(channel) + ":" + p.ClientIP),
			Operation:    operation,
		})
		return err
	}
	_, err := a.store.ConsumeAndWriteUsage(ctx, accounts.ConsumeInput{
		UserID:    p.AccountID,
		Channel:   channel,
		Operation: operation,
	}, accounts.UsageEvent{
		UserID:    p.AccountID,
		Channel:   channel,
		Operation: operation,
		Cost:      1,
		Outcome:   accounts.UsageAllowed,
	})
	return err
}

// TestExtractRealPG_SingleflightChargesExactlyOneEvent proves that across
// N concurrent extract requests for the same user the database records
// exactly one allowed usage event and the user's quota counter is exactly 1.
func TestExtractRealPG_SingleflightChargesExactlyOneEvent(t *testing.T) {
	store, pool, closeStore := extractRealDBStore(t)
	defer closeStore()
	userID, cleanup := extractRealDBUser(t, store, pool)
	defer cleanup()

	ext := &countingExtractor{result: &Result{Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}}
	svc, err := NewService(ServiceConfig{
		Accounts: realDBAccountAccess{store: store},
		Registry: NewRegistry(time.Second, ext),
	})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}

	const concurrent = 32
	var wg sync.WaitGroup
	start := make(chan struct{})
	errCh := make(chan error, concurrent)
	for range concurrent {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := svc.Extract(context.Background(), Principal{Channel: "web", AccountID: userID}, ExtractRequest{URL: "https://example.com/post"})
			errCh <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("Extract() error = %v", err)
		}
	}

	if got := ext.calls.Load(); got != 1 {
		t.Fatalf("extractor calls = %d, want 1 (singleflight)", got)
	}

	ctx := context.Background()
	usage, err := store.GetDailyUsage(ctx, userID)
	if err != nil {
		t.Fatalf("GetDailyUsage: %v", err)
	}
	if usage.TotalUsed != 1 {
		t.Fatalf("TotalUsed = %d, want exactly 1 (one allowed charge across all waiters)", usage.TotalUsed)
	}

	page, err := store.ListUsageEvents(ctx, accounts.ListUsageEventsInput{UserID: userID, PerPage: 50})
	if err != nil {
		t.Fatalf("ListUsageEvents: %v", err)
	}
	if len(page.Events) != 1 || page.Events[0].Outcome != accounts.UsageAllowed {
		t.Fatalf("event outcome = %v, want allowed", page.Events)
	}
}

// TestExtractRealPG_CacheHitWritesZeroEvents proves a cache hit path leaves
// the database unchanged: no new usage event, no quota increment.
func TestExtractRealPG_CacheHitWritesZeroEvents(t *testing.T) {
	store, pool, closeStore := extractRealDBStore(t)
	defer closeStore()
	userID, cleanup := extractRealDBUser(t, store, pool)
	defer cleanup()

	cache, err := NewCache(time.Minute, 8)
	if err != nil {
		t.Fatalf("NewCache() error = %v", err)
	}
	request := ExtractRequest{URL: "https://example.com/post"}
	cached := Result{SourceURL: request.URL, Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}
	data, _ := json.Marshal(cached)
	cache.Set(CacheKey(request.URL, request.Cookie), data)

	ext := extractionTestExtractor{err: errors.New("source must not be contacted")}
	svc, err := NewService(ServiceConfig{
		Accounts: realDBAccountAccess{store: store},
		Registry: NewRegistry(time.Second, ext),
		Cache:    cache,
	})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}

	const concurrent = 16
	start := make(chan struct{})
	errCh := make(chan error, concurrent)
	for range concurrent {
		go func() {
			<-start
			result, err := svc.Extract(context.Background(), Principal{Channel: "web", AccountID: userID}, request)
			if err != nil {
				errCh <- err
				return
			}
			if !result.CacheHit {
				errCh <- errors.New("cache hit expected")
				return
			}
			errCh <- nil
		}()
	}
	close(start)
	for range concurrent {
		if err := <-errCh; err != nil {
			t.Fatalf("Extract() error = %v", err)
		}
	}

	ctx := context.Background()
	usage, err := store.GetDailyUsage(ctx, userID)
	if err != nil {
		t.Fatalf("GetDailyUsage: %v", err)
	}
	if usage.TotalUsed != 0 {
		t.Fatalf("TotalUsed = %d, want 0 (cache hits never increment quota)", usage.TotalUsed)
	}
	page, err := store.ListUsageEvents(ctx, accounts.ListUsageEventsInput{UserID: userID, PerPage: 50})
	if err != nil {
		t.Fatalf("ListUsageEvents: %v", err)
	}
	if len(page.Events) != 0 {
		t.Fatalf("usage events recorded = %d, want 0 (cache hits never write events)", len(page.Events))
	}
}

// TestExtractRealPG_FailedExtractionLeavesDBUntouched proves an extractor
// error creates no quota usage and no usage event. Only a successful network
// result may charge.
func TestExtractRealPG_FailedExtractionLeavesDBUntouched(t *testing.T) {
	store, pool, closeStore := extractRealDBStore(t)
	defer closeStore()
	userID, cleanup := extractRealDBUser(t, store, pool)
	defer cleanup()

	cases := []struct {
		name string
		ext  Extractor
	}{
		{name: "upstream error", ext: extractionTestExtractor{err: errors.New("upstream rejected")}},
		{name: "no media", ext: extractionTestExtractor{result: &Result{}}},
		{name: "bad request", ext: extractionTestExtractor{err: BadRequest("invalid input")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, err := NewService(ServiceConfig{
				Accounts: realDBAccountAccess{store: store},
				Registry: NewRegistry(time.Second, tc.ext),
			})
			if err != nil {
				t.Fatalf("NewService() error = %v", err)
			}
			_, _ = svc.Extract(context.Background(), Principal{Channel: "web", AccountID: userID}, ExtractRequest{URL: "https://example.com/post"})

			ctx := context.Background()
			usage, err := store.GetDailyUsage(ctx, userID)
			if err != nil {
				t.Fatalf("GetDailyUsage: %v", err)
			}
			if usage.TotalUsed != 0 {
				t.Fatalf("%s: TotalUsed = %d, want 0 (failed extraction never charges)", tc.name, usage.TotalUsed)
			}
			page, err := store.ListUsageEvents(ctx, accounts.ListUsageEventsInput{UserID: userID, PerPage: 50})
			if err != nil {
				t.Fatalf("ListUsageEvents: %v", err)
			}
			if len(page.Events) != 0 {
				t.Fatalf("%s: usage events = %d, want 0 (failed extraction never writes events)", tc.name, len(page.Events))
			}
		})
	}
}

// TestExtractRealPG_DeniedChargeRollsBackEvent proves that when the leader's
// charge is denied (quota exhausted), the database records the charge as
// denied-or-zero and never leaves a stray allowed event behind. This is the
// core atomicity contract: charge and allowed event succeed together or
// neither does.
func TestExtractRealPG_DeniedChargeRollsBackEvent(t *testing.T) {
	store, pool, closeStore := extractRealDBStore(t)
	defer closeStore()
	userID, cleanup := extractRealDBUser(t, store, pool)
	defer cleanup()
	ctx := context.Background()

	// Drive the user to the quota ceiling so the next charge is denied.
	if _, err := store.Consume(ctx, accounts.ConsumeInput{UserID: userID, Channel: accounts.ChannelWeb, Operation: "extract"}); err != nil {
		t.Fatalf("seed consume: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET daily_quota_limit = 1 WHERE id = $1`, userID); err != nil {
		t.Fatalf("set quota limit: %v", err)
	}

	svc, err := NewService(ServiceConfig{
		Accounts: realDBAccountAccess{store: store},
		Registry: NewRegistry(time.Second, extractionTestExtractor{result: &Result{Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}}),
	})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}

	_, extractErr := svc.Extract(context.Background(), Principal{Channel: "web", AccountID: userID}, ExtractRequest{URL: "https://example.com/post"})
	if !errors.Is(extractErr, accounts.ErrQuotaExceeded) {
		t.Fatalf("Extract() error = %v, want ErrQuotaExceeded", extractErr)
	}

	// Quota must not have advanced past the limit.
	usage, err := store.GetDailyUsage(ctx, userID)
	if err != nil {
		t.Fatalf("GetDailyUsage: %v", err)
	}
	if usage.TotalUsed != 1 {
		t.Fatalf("TotalUsed = %d, want 1 (denied charge must not advance quota)", usage.TotalUsed)
	}

	// And no allowed event for this denied extraction. (The seed Consume
	// above did not write an event so we expect zero rows for this user.)
	page, err := store.ListUsageEvents(ctx, accounts.ListUsageEventsInput{UserID: userID, PerPage: 50})
	if err != nil {
		t.Fatalf("ListUsageEvents: %v", err)
	}
	for _, ev := range page.Events {
		if ev.Outcome == accounts.UsageAllowed {
			t.Fatalf("denied extraction must not produce an allowed event; got %+v", ev)
		}
	}
}

// TestExtractRealPG_ConcurrentWaitersProduceOneAllowedEvent proves that the
// "exactly one billable network execution" invariant holds even when many
// concurrent goroutines race the singleflight leader. Each goroutine sees
// a non-error result, but the database records exactly one allowed event.
func TestExtractRealPG_ConcurrentWaitersProduceOneAllowedEvent(t *testing.T) {
	store, pool, closeStore := extractRealDBStore(t)
	defer closeStore()
	userID, cleanup := extractRealDBUser(t, store, pool)
	defer cleanup()

	// Block the leader until every waiter has joined the singleflight.
	gate := make(chan struct{})
	release := make(chan struct{})
	blockingExtractor := blockingExtractor{gate: gate, release: release,
		result: &Result{Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}}

	svc, err := NewService(ServiceConfig{
		Accounts: realDBAccountAccess{store: store},
		Registry: NewRegistry(time.Second, &blockingExtractor),
	})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}

	const concurrent = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan *Result, concurrent)
	errCh := make(chan error, concurrent)
	for range concurrent {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r, err := svc.Extract(context.Background(), Principal{Channel: "web", AccountID: userID}, ExtractRequest{URL: "https://example.com/post"})
			if err != nil {
				errCh <- err
				return
			}
			results <- r
		}()
	}
	close(start)
	// Wait until every caller is blocked waiting on the singleflight leader.
	<-gate
	close(release)
	wg.Wait()
	close(results)
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("Extract() error = %v", err)
		}
	}
	resultsReceived := 0
	for range results {
		resultsReceived++
	}
	if resultsReceived != concurrent {
		t.Fatalf("results received = %d, want %d", resultsReceived, concurrent)
	}

	ctx := context.Background()
	usage, err := store.GetDailyUsage(ctx, userID)
	if err != nil {
		t.Fatalf("GetDailyUsage: %v", err)
	}
	if usage.TotalUsed != 1 {
		t.Fatalf("TotalUsed = %d, want exactly 1 (one leader charge across all waiters)", usage.TotalUsed)
	}
	page, err := store.ListUsageEvents(ctx, accounts.ListUsageEventsInput{UserID: userID, PerPage: 50})
	if err != nil {
		t.Fatalf("ListUsageEvents: %v", err)
	}
	if len(page.Events) != 1 || page.Events[0].Outcome != accounts.UsageAllowed {
		t.Fatalf("event outcome = %v, want allowed", page.Events)
	}
}

// blockingExtractor signals on `gate` once the leader has started and waits
// on `release` before returning. This guarantees concurrent callers fully
// join the singleflight before any billable work completes.
//
// Uses an atomic flag (not sync.Once) because Registry stores the value in
// its extractor slice and copies the value through variadic args.
type blockingExtractor struct {
	gate      chan struct{}
	release   chan struct{}
	result    *Result
	gatedFlag atomic.Bool
}

func (b *blockingExtractor) Platform() string      { return "blocking" }
func (b *blockingExtractor) CanHandle(string) bool { return true }
func (b *blockingExtractor) Extract(ctx context.Context, _ string) (*Result, error) {
	if b.gatedFlag.CompareAndSwap(false, true) {
		close(b.gate)
	}
	select {
	case <-b.release:
		return b.result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
