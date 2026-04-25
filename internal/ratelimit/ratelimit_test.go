package ratelimit_test

import (
	"testing"
	"time"

	"fetchmoona/internal/ratelimit"
)

func TestTokenBucketLimiter_AllowsUpToRPS(t *testing.T) {
	limiter := ratelimit.NewTokenBucketLimiter(ratelimit.Config{DefaultRPS: 5})

	allowed := 0
	for i := 0; i < 10; i++ {
		if limiter.Allow("youtube") {
			allowed++
		}
	}
	if allowed != 5 {
		t.Errorf("expected 5 allowed, got %d", allowed)
	}
}

func TestTokenBucketLimiter_RefillsOverTime(t *testing.T) {
	limiter := ratelimit.NewTokenBucketLimiter(ratelimit.Config{DefaultRPS: 2})

	// Drain the bucket.
	for i := 0; i < 2; i++ {
		limiter.Allow("twitter")
	}
	if limiter.Allow("twitter") {
		t.Error("expected rate limit to be exceeded after draining bucket")
	}

	// Wait for refill (1 token per 500ms at 2 RPS).
	time.Sleep(600 * time.Millisecond)
	if !limiter.Allow("twitter") {
		t.Error("expected token to be available after refill period")
	}
}

func TestTokenBucketLimiter_PerPlatformRPS(t *testing.T) {
	limiter := ratelimit.NewTokenBucketLimiter(ratelimit.Config{
		DefaultRPS:     10,
		PerPlatformRPS: map[string]int{"instagram": 2},
	})

	// instagram should be limited to 2
	igAllowed := 0
	for i := 0; i < 5; i++ {
		if limiter.Allow("instagram") {
			igAllowed++
		}
	}
	if igAllowed != 2 {
		t.Errorf("instagram: expected 2 allowed, got %d", igAllowed)
	}

	// youtube should use default (10)
	ytAllowed := 0
	for i := 0; i < 15; i++ {
		if limiter.Allow("youtube") {
			ytAllowed++
		}
	}
	if ytAllowed != 10 {
		t.Errorf("youtube: expected 10 allowed, got %d", ytAllowed)
	}
}

func TestTokenBucketLimiter_DefaultRPS_FallsBackTo10(t *testing.T) {
	limiter := ratelimit.NewTokenBucketLimiter(ratelimit.Config{})

	allowed := 0
	for i := 0; i < 20; i++ {
		if limiter.Allow("tiktok") {
			allowed++
		}
	}
	if allowed != 10 {
		t.Errorf("expected default 10 allowed, got %d", allowed)
	}
}

func TestTokenBucketLimiter_IndependentPlatforms(t *testing.T) {
	limiter := ratelimit.NewTokenBucketLimiter(ratelimit.Config{DefaultRPS: 3})

	// Drain platform A
	for i := 0; i < 3; i++ {
		limiter.Allow("platformA")
	}

	// Platform B should still have tokens
	if !limiter.Allow("platformB") {
		t.Error("platformB should not be affected by platformA's rate limit")
	}
}
