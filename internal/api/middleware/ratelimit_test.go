package middleware

import (
	"testing"
	"time"
)

func (l *RateLimiter) bucketCount() int {
	count := 0
	for i := range l.shards {
		l.shards[i].mu.Lock()
		count += len(l.shards[i].buckets)
		l.shards[i].mu.Unlock()
	}
	return count
}

func TestRateLimiterEviction(t *testing.T) {
	limiter := NewRateLimiter(10, 10)
	if limiter == nil {
		t.Fatal("NewRateLimiter returned nil")
	}
	defer limiter.Stop()

	// Override now function for testing
	baseTime := time.Now()
	limiter.now = func() time.Time { return baseTime }

	// Create some buckets
	limiter.Allow("key1")
	limiter.Allow("key2")
	limiter.Allow("key3")

	if limiter.bucketCount() != 3 {
		t.Fatalf("expected 3 buckets, got %d", limiter.bucketCount())
	}

	// Advance time by 2 hours
	limiter.now = func() time.Time { return baseTime.Add(2 * time.Hour) }

	// Manually trigger eviction
	limiter.evictStale(time.Hour)

	if limiter.bucketCount() != 0 {
		t.Fatalf("expected 0 buckets after eviction, got %d", limiter.bucketCount())
	}
}

func TestRateLimiterAllowWithRetry(t *testing.T) {
	limiter := NewRateLimiter(1, 2) // 1 req/sec, burst 2
	if limiter == nil {
		t.Fatal("NewRateLimiter returned nil")
	}
	defer limiter.Stop()

	// First two should succeed (burst)
	if allowed, _ := limiter.AllowWithRetry("test"); !allowed {
		t.Error("first request should be allowed")
	}
	if allowed, _ := limiter.AllowWithRetry("test"); !allowed {
		t.Error("second request should be allowed")
	}

	// Third should fail
	if allowed, wait := limiter.AllowWithRetry("test"); allowed {
		t.Error("third request should be denied")
	} else if wait <= 0 {
		t.Error("wait time should be positive")
	}
}

func TestRateLimiterNilSafety(t *testing.T) {
	var limiter *RateLimiter

	// Should not panic
	if !limiter.Allow("test") {
		t.Error("nil limiter should allow all requests")
	}

	limiter.Stop() // Should not panic
}
