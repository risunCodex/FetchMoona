package downloader

import (
	"context"
	"encoding/json"
	"errors"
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
