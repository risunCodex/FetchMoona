package extract

import (
	"context"
	"net/url"
	"testing"
	"time"
)

type cacheValidatorStub struct{}

func (cacheValidatorStub) Validate(_ context.Context, rawURL string) (*url.URL, error) {
	return url.Parse(rawURL)
}

type cacheExtractorStub struct {
	calls  int
	result *Result
}

func (s *cacheExtractorStub) Match(string) bool { return true }

func (s *cacheExtractorStub) Extract(context.Context, string, ExtractOptions) (*Result, error) {
	s.calls++
	return s.result, nil
}

func TestFileCacheGetSet(t *testing.T) {
	cache, err := NewFileCache(t.TempDir(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	key := CacheKey("https://example.com", ExtractOptions{})
	if err := cache.Set(key, &Result{Platform: "example", ContentType: "post"}); err != nil {
		t.Fatal(err)
	}
	result, ok, err := cache.Get(key)
	if err != nil || !ok {
		t.Fatalf("cache get failed: ok=%v err=%v", ok, err)
	}
	if result.Platform != "example" {
		t.Fatalf("platform = %q", result.Platform)
	}
}

func TestServiceUsesCache(t *testing.T) {
	cache, err := NewFileCache(t.TempDir(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	extractor := &cacheExtractorStub{result: &Result{Platform: "twitter", ContentType: "post", Media: []MediaItem{}}}
	service := NewService(NewRegistry(Entry{Platform: "twitter", Extractor: extractor}), nil, cacheValidatorStub{}, cache)
	for i := 0; i < 2; i++ {
		if _, err := service.Extract(context.Background(), "https://x.com/example/status/1", ExtractOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if extractor.calls != 1 {
		t.Fatalf("extractor calls = %d, want 1", extractor.calls)
	}
}

func TestCacheTTLForEphemeralResultIsShortened(t *testing.T) {
	ttl := cacheTTLForResult(time.Minute, &Result{Media: []MediaItem{{Sources: []MediaSource{{URL: "https://example.com/video.mp4?token=abc&expires=1"}}}}})
	if ttl >= time.Minute {
		t.Fatalf("ttl = %s, want shortened ttl", ttl)
	}
}
