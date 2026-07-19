package downloader

import (
	"context"
	"encoding/json"
	"errors"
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
