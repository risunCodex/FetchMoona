package downloader

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type extractionTestAccountAccess struct {
	calls int
	err   error
}

func (a *extractionTestAccountAccess) Authorize(context.Context, Principal, string) error {
	a.calls++
	return a.err
}

type extractionTestExtractor struct {
	result *Result
	err    error
}

func (e extractionTestExtractor) Platform() string      { return "test" }
func (e extractionTestExtractor) CanHandle(string) bool { return true }
func (e extractionTestExtractor) Extract(context.Context, string) (*Result, error) {
	return e.result, e.err
}

type countingExtractor struct {
	result *Result
	calls  atomic.Int32
}

func (e *countingExtractor) Platform() string      { return "test" }
func (e *countingExtractor) CanHandle(string) bool { return true }
func (e *countingExtractor) Extract(context.Context, string) (*Result, error) {
	e.calls.Add(1)
	time.Sleep(20 * time.Millisecond)
	return e.result, nil
}

func TestRegistryFallsBackAfterNativeExtractorFailure(t *testing.T) {
	native := extractionTestExtractor{err: errors.New("native provider rejected page")}
	fallback := extractionTestExtractor{result: &Result{Platform: "fallback", Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}}
	result, err := NewRegistry(time.Second, native, fallback).Extract(context.Background(), "https://example.com/post")
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if result.Platform != "fallback" {
		t.Fatalf("result platform = %q, want fallback", result.Platform)
	}
}

func TestRegistryFallsBackAfterAuthRequired(t *testing.T) {
	native := extractionTestExtractor{err: AuthRequired()}
	fallback := extractionTestExtractor{result: &Result{Platform: "ytdlp", Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}}
	result, err := NewRegistry(time.Second, native, fallback).Extract(context.Background(), "https://example.com/post")
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if result.Platform != "ytdlp" {
		t.Fatalf("result platform = %q, want ytdlp", result.Platform)
	}
}

func TestRegistryGivesEachExtractorFreshTimeout(t *testing.T) {
	// Shared chain budget would leave ~30ms after native and starve fallback.
	native := &timedExtractor{delay: 70 * time.Millisecond, err: Upstream("native slow fail", nil)}
	fallback := &timedExtractor{delay: 50 * time.Millisecond, result: &Result{Platform: "ytdlp", Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}}
	result, err := NewRegistry(100*time.Millisecond, native, fallback).Extract(context.Background(), "https://example.com/post")
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if result.Platform != "ytdlp" {
		t.Fatalf("result platform = %q, want ytdlp", result.Platform)
	}
}

type timedExtractor struct {
	delay  time.Duration
	result *Result
	err    error
}

func (e *timedExtractor) Platform() string      { return "test" }
func (e *timedExtractor) CanHandle(string) bool { return true }
func (e *timedExtractor) Extract(ctx context.Context, _ string) (*Result, error) {
	select {
	case <-time.After(e.delay):
		return e.result, e.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestExtractCacheHitSkipsSourceAndQuota(t *testing.T) {
	cache, err := NewCache(time.Minute, 1)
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

	access := &extractionTestAccountAccess{}
	service, err := NewService(ServiceConfig{
		Accounts: access,
		Cache:    cache,
		Registry: NewRegistry(time.Second, extractionTestExtractor{err: errors.New("source must not be contacted")}),
	})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	result, err := service.Extract(context.Background(), Principal{Channel: "web", ClientIP: "127.0.0.1"}, request)
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if result == nil || len(result.Media) != 1 || result.Media[0].URL != cached.Media[0].URL {
		t.Fatalf("Extract() result = %#v, want cached result", result)
	}
	if access.calls != 0 {
		t.Fatalf("Authorize() calls = %d, want 0 for cache hit", access.calls)
	}
}

func TestExtractSingleflightSharesOneUpstreamExtraction(t *testing.T) {
	extractor := &countingExtractor{result: &Result{Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}}
	access := &extractionTestAccountAccess{}
	service, err := NewService(ServiceConfig{
		Accounts: access,
		Registry: NewRegistry(time.Second, extractor),
	})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}

	start := make(chan struct{})
	errCh := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, extractErr := service.Extract(context.Background(), Principal{Channel: "web", ClientIP: "127.0.0.1"}, ExtractRequest{URL: "https://example.com/post"})
			errCh <- extractErr
		}()
	}
	close(start)
	for range 2 {
		if err := <-errCh; err != nil {
			t.Fatalf("Extract() error = %v", err)
		}
	}
	if extractor.calls.Load() != 1 {
		t.Fatalf("extractor calls = %d, want 1", extractor.calls.Load())
	}
	if access.calls != 1 {
		t.Fatalf("Authorize() calls = %d, want 1", access.calls)
	}
}

func TestCachedExtractResultRejectsBlockedMediaURLs(t *testing.T) {
	cache, err := NewCache(time.Minute, 1)
	if err != nil {
		t.Fatalf("NewCache() error = %v", err)
	}
	request := ExtractRequest{URL: "https://example.com/post"}
	data, err := json.Marshal(Result{SourceURL: request.URL, Media: []MediaItem{{URL: "http://127.0.0.1/private.mp4", Ext: "mp4"}}})
	if err != nil {
		t.Fatalf("marshal cached result: %v", err)
	}
	cache.Set(CacheKey(request.URL, request.Cookie), data)
	service, err := NewService(ServiceConfig{
		Cache:    cache,
		Registry: NewRegistry(time.Second, extractionTestExtractor{err: errors.New("source must not be contacted")}),
	})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	if result := service.cachedExtractResult(CacheKey(request.URL, request.Cookie), request.URL); result != nil {
		t.Fatalf("cachedExtractResult() = %#v, want nil for blocked media URL", result)
	}
	if cache.Get(CacheKey(request.URL, request.Cookie)) != nil {
		t.Fatal("blocked cache entry must be evicted")
	}
}

func TestExtractChargesOnlyAfterDownloadableMediaIsResolved(t *testing.T) {
	cases := []struct {
		name       string
		result     *Result
		extractErr error
		wantCharge int
	}{
		{name: "extract failure", extractErr: errors.New("upstream rejected request"), wantCharge: 0},
		{name: "no media", result: &Result{}, wantCharge: 0},
		{name: "media resolved", result: &Result{Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}, wantCharge: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			access := &extractionTestAccountAccess{}
			service, err := NewService(ServiceConfig{
				Accounts: access,
				Registry: NewRegistry(time.Second, extractionTestExtractor{result: tc.result, err: tc.extractErr}),
			})
			if err != nil {
				t.Fatalf("NewService() error = %v", err)
			}

			_, _ = service.Extract(context.Background(), Principal{Channel: "web", ClientIP: "127.0.0.1"}, ExtractRequest{URL: "https://example.com/post"})
			if access.calls != tc.wantCharge {
				t.Fatalf("Authorize() calls = %d, want %d", access.calls, tc.wantCharge)
			}
		})
	}
}

// ---- Circuit breaker policy tests (task 3) ----

func TestCircuitBreakerIgnoresClientErrors(t *testing.T) {
	cb := NewCircuitBreaker()
	platform := "test-platform"

	// Record many bad_request / no_media / unsupported failures — must NOT open circuit.
	for range 6 {
		cb.RecordFailureKind(platform, KindBadRequest)
		cb.RecordFailureKind(platform, KindNoMedia)
		cb.RecordFailureKind(platform, KindUnsupported)
	}

	if err := cb.Allow(platform); err != nil {
		t.Fatalf("Allow() = %v, circuit must stay closed for client errors", err)
	}
	if state := cb.GetState(platform); state != CircuitClosed {
		t.Fatalf("GetState() = %d, want CircuitClosed", state)
	}
}

func TestCircuitBreakerOpensOnUpstreamErrors(t *testing.T) {
	cb := NewCircuitBreaker()
	platform := "test-platform"

	// Upstream errors and timeouts must open the circuit.
	for range 6 {
		cb.RecordFailureKind(platform, KindUpstream)
	}

	if err := cb.Allow(platform); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("Allow() = %v, circuit must be open", err)
	}
	if state := cb.GetState(platform); state != CircuitOpen {
		t.Fatalf("GetState() = %d, want CircuitOpen", state)
	}
}

func TestCircuitBreakerRecordFailureAlwaysCounts(t *testing.T) {
	// The legacy RecordFailure (no kind) always increments, simulating panics
	// and other unwrapped errors. Threshold is 5 → opens on 5th failure.
	cb := NewCircuitBreaker()
	platform := "test-platform"

	for range 4 {
		cb.RecordFailure(platform)
	}
	if err := cb.Allow(platform); err != nil {
		t.Fatalf("Allow() = %v after 4 failures, circuit must still be closed", err)
	}
	cb.RecordFailure(platform) // 5th → opens
	if err := cb.Allow(platform); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("Allow() = %v on 5th failure, circuit must open", err)
	}
}

// ---- Registry shouldContinue / fallback tests (task 4) ----

func TestRegistryContinuesOnUpstreamError(t *testing.T) {
	// Native fails with upstream; ytdlp recovers.
	native := extractionTestExtractor{err: Upstream("provider error", nil)}
	fallback := extractionTestExtractor{result: &Result{Platform: "ytdlp", Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}}
	result, err := NewRegistry(time.Second, native, fallback).Extract(context.Background(), "https://example.com/post")
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if result.Platform != "ytdlp" {
		t.Fatalf("result platform = %q, want ytdlp", result.Platform)
	}
}

func TestRegistryStopsOnParentCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ext := extractionTestExtractor{result: &Result{Platform: "test", Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}}
	_, err := NewRegistry(time.Second, ext).Extract(ctx, "https://example.com/post")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Extract() error = %v, want context.Canceled", err)
	}
}

func TestRegistryContinuesAfterNoMedia(t *testing.T) {
	// Native returns no media; should continue to ytdlp which finds content.
	native := extractionTestExtractor{err: NoMedia()}
	fallback := extractionTestExtractor{result: &Result{Platform: "ytdlp", Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}}
	result, err := NewRegistry(time.Second, native, fallback).Extract(context.Background(), "https://example.com/post")
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if result.Platform != "ytdlp" {
		t.Fatalf("result platform = %q, want ytdlp", result.Platform)
	}
}

// ---- Singleflight billing: waiters do not pay (task 2.2) ----

func TestExtractSingleflightWaitersNotCharged(t *testing.T) {
	extractor := &countingExtractor{result: &Result{Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}}
	access := &extractionTestAccountAccess{}
	service, err := NewService(ServiceConfig{
		Accounts: access,
		Registry: NewRegistry(time.Second, extractor),
	})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}

	concurrent := 5
	start := make(chan struct{})
	errCh := make(chan error, concurrent)
	for range concurrent {
		go func() {
			<-start
			_, extractErr := service.Extract(context.Background(), Principal{Channel: "web", ClientIP: "127.0.0.1"}, ExtractRequest{URL: "https://example.com/post"})
			errCh <- extractErr
		}()
	}
	close(start)
	for range concurrent {
		if err := <-errCh; err != nil {
			t.Fatalf("Extract() error = %v", err)
		}
	}
	if extractor.calls.Load() != 1 {
		t.Fatalf("extractor calls = %d, want 1 (singleflight)", extractor.calls.Load())
	}
	if access.calls != 1 {
		t.Fatalf("Authorize() calls = %d, want exactly 1 charge for leader (not per waiter)", access.calls)
	}
}

func TestExtractCacheHitZeroCharges(t *testing.T) {
	cache, err := NewCache(time.Minute, 1)
	if err != nil {
		t.Fatalf("NewCache() error = %v", err)
	}
	request := ExtractRequest{URL: "https://example.com/post"}
	cached := Result{SourceURL: request.URL, Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}}
	data, _ := json.Marshal(cached)
	cache.Set(CacheKey(request.URL, request.Cookie), data)

	access := &extractionTestAccountAccess{}
	service, _ := NewService(ServiceConfig{
		Accounts: access,
		Cache:    cache,
		Registry: NewRegistry(time.Second, extractionTestExtractor{err: errors.New("must not be called")}),
	})

	result, err := service.Extract(context.Background(), Principal{Channel: "web", ClientIP: "127.0.0.1"}, request)
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if !result.CacheHit {
		t.Fatal("result.CacheHit must be true")
	}
	if access.calls != 0 {
		t.Fatalf("Authorize() calls = %d, want 0 (cache hit never bills)", access.calls)
	}
}

// ---- Error kind mapping tests (task 1) ----

func TestExtractErrorKindMapping(t *testing.T) {
	cases := []struct {
		kind ErrorKind
	}{
		{KindBadRequest},
		{KindUnsupported},
		{KindNoMedia},
		{KindAuthRequired},
		{KindTimeout},
		{KindUpstream},
	}
	for _, tc := range cases {
		t.Run(string(tc.kind), func(t *testing.T) {
			var err error
			switch tc.kind {
			case KindBadRequest:
				err = BadRequest("test")
			case KindUnsupported:
				err = Unsupported("https://example.com/test")
			case KindNoMedia:
				err = NoMedia()
			case KindAuthRequired:
				err = AuthRequired()
			case KindTimeout:
				err = Timeout("test")
			case KindUpstream:
				err = Upstream("test", errors.New("wrapped"))
			}
			var ee *ExtractError
			if !errors.As(err, &ee) {
				t.Fatalf("errors.As failed for %s", tc.kind)
			}
			if ee.Kind != tc.kind {
				t.Fatalf("Kind = %s, want %s", ee.Kind, tc.kind)
			}
			// Messages must never contain paths or stack traces.
			msg := err.Error()
			if strings.Contains(msg, ".go") {
				t.Fatalf("error message leaks .go source: %q", msg)
			}
			if strings.Contains(msg, "\\") && !strings.Contains(msg, "https:\\") {
				t.Fatalf("error message leaks path separators: %q", msg)
			}
		})
	}
}

// ---- Panic recovery: extractor panic continues fallback (task 5.3) ----

type panickingExtractor struct {
	platform string
}

func (e *panickingExtractor) Platform() string      { return e.platform }
func (e *panickingExtractor) CanHandle(string) bool { return true }
func (e *panickingExtractor) Extract(context.Context, string) (*Result, error) {
	panic("simulated provider crash")
}

func TestRegistryContinuesAfterExtractorPanic(t *testing.T) {
	// panic-er goes first, fallback succeeds
	fallback := extractionTestExtractor{
		result: &Result{Platform: "fallback", Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}},
	}
	registry := NewRegistry(5*time.Second,
		&panickingExtractor{platform: "crashy"},
		fallback,
	)
	result, err := registry.Extract(context.Background(), "https://example.com/post")
	if err != nil {
		t.Fatalf("expected fallback to succeed after panic, got: %v", err)
	}
	if result.Platform != "fallback" {
		t.Errorf("platform = %q, want fallback", result.Platform)
	}
}

// ---- Cache-before-circuit ordering: cached results survive an open breaker ----

// openCircuit forces the circuit breaker past its failure threshold so any
// subsequent Allow() call rejects. Used to prove cache hits bypass the breaker.
func openCircuit(cb *CircuitBreaker, platform string) {
	cb.Reset(platform)
	for range 10 {
		cb.RecordFailureKind(platform, KindUpstream)
		if cb.GetState(platform) == CircuitOpen {
			return
		}
	}
	panic("test setup: failed to open circuit")
}

func TestExtractCircuitOpenServesCachedResult(t *testing.T) {
	// Regression for the cascade amplifier: when the circuit opens (5+
	// upstream failures on a platform), previously-resolved cached entries
	// must still be served. The breaker only gates NEW upstream calls.
	cache, err := NewCache(time.Minute, 1)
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

	// Extractor must not be called — source is bypassed by the cache hit.
	extractor := extractionTestExtractor{err: errors.New("source must not be contacted while circuit is open")}
	access := &extractionTestAccountAccess{}
	service, err := NewService(ServiceConfig{
		Accounts: access,
		Cache:    cache,
		Registry: NewRegistry(time.Second, extractor),
	})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}

	// Pre-open the circuit for the "test" platform.
	openCircuit(service.circuit, extractor.Platform())
	if state := service.circuit.GetState(extractor.Platform()); state != CircuitOpen {
		t.Fatalf("setup: circuit state = %d, want CircuitOpen", state)
	}

	result, err := service.Extract(context.Background(), Principal{Channel: "web", ClientIP: "127.0.0.1"}, request)
	if err != nil {
		t.Fatalf("Extract() error = %v, cache hit must bypass open circuit", err)
	}
	if result == nil || len(result.Media) != 1 || result.Media[0].URL != cached.Media[0].URL {
		t.Fatalf("Extract() result = %#v, want cached result", result)
	}
	if !result.CacheHit {
		t.Fatal("result.CacheHit must be true for cache hit during open circuit")
	}
	if access.calls != 0 {
		t.Fatalf("Authorize() calls = %d, want 0 (cache hit never bills)", access.calls)
	}
}

func TestExtractCircuitOpenPlusCacheMissReturns502(t *testing.T) {
	// Counterpart: an open circuit still blocks NEW upstream calls when the
	// cache has no entry. Callers see KindUpstream ("platform temporarily
	// unavailable") which the HTTP transport maps to 502.
	cache, err := NewCache(time.Minute, 1)
	if err != nil {
		t.Fatalf("NewCache() error = %v", err)
	}
	extractor := extractionTestExtractor{
		result: &Result{Media: []MediaItem{{URL: "https://cdn.example/media.mp4", Ext: "mp4"}}},
	}
	access := &extractionTestAccountAccess{}
	service, err := NewService(ServiceConfig{
		Accounts: access,
		Cache:    cache,
		Registry: NewRegistry(time.Second, extractor),
	})
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}

	openCircuit(service.circuit, extractor.Platform())

	// Use a URL the cache does not have. If the fix is wrong, this would
	// either call the extractor (circuit shouldn't allow) or return success
	// by hitting the cached path we just verified is gated only by key.
	request := ExtractRequest{URL: "https://example.com/uncached"}
	result, extractErr := service.Extract(context.Background(), Principal{Channel: "web", ClientIP: "127.0.0.1"}, request)

	if result != nil {
		t.Fatalf("Extract() result = %#v, want nil for circuit-open + cache miss", result)
	}
	if extractErr == nil {
		t.Fatal("Extract() error = nil, want KindUpstream ErrCircuitOpen")
	}
	var ee *ExtractError
	if !errors.As(extractErr, &ee) {
		t.Fatalf("Extract() error = %v, want *ExtractError", extractErr)
	}
	if ee.Kind != KindUpstream {
		t.Fatalf("Extract() kind = %q, want %q", ee.Kind, KindUpstream)
	}
	if !errors.Is(extractErr, ErrCircuitOpen) {
		t.Fatalf("Extract() error chain = %v, want ErrCircuitOpen in chain", extractErr)
	}
	if access.calls != 0 {
		t.Fatalf("Authorize() calls = %d, want 0 (circuit-open short-circuits before billing)", access.calls)
	}
}
