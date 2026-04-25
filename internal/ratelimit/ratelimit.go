package ratelimit

import (
	"sync"
	"time"
)

// RateLimiter controls request rate per platform.
type RateLimiter interface {
	Allow(platform string) bool
}

// Config holds rate limit settings.
type Config struct {
	// PerPlatformRPS overrides the default RPS for specific platforms.
	PerPlatformRPS map[string]int
	// DefaultRPS is used when a platform has no specific override.
	DefaultRPS int
}

type bucket struct {
	mu       sync.Mutex
	tokens   float64
	capacity float64
	rate     float64 // tokens per nanosecond
	lastTick time.Time
}

func newBucket(rps int) *bucket {
	cap := float64(rps)
	return &bucket{
		tokens:   cap,
		capacity: cap,
		rate:     float64(rps) / float64(time.Second),
		lastTick: time.Now(),
	}
}

func (b *bucket) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	elapsed := now.Sub(b.lastTick)
	b.lastTick = now
	b.tokens += float64(elapsed) * b.rate
	if b.tokens > b.capacity {
		b.tokens = b.capacity
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// TokenBucketLimiter is a simple in-memory token bucket rate limiter.
type TokenBucketLimiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	cfg     Config
}

// NewTokenBucketLimiter creates a new TokenBucketLimiter with the given config.
// DefaultRPS defaults to 10 if not set.
func NewTokenBucketLimiter(cfg Config) *TokenBucketLimiter {
	if cfg.DefaultRPS <= 0 {
		cfg.DefaultRPS = 10
	}
	return &TokenBucketLimiter{
		buckets: make(map[string]*bucket),
		cfg:     cfg,
	}
}

// Allow returns true if the request for the given platform is within the rate limit.
func (l *TokenBucketLimiter) Allow(platform string) bool {
	l.mu.Lock()
	b, ok := l.buckets[platform]
	if !ok {
		rps := l.cfg.DefaultRPS
		if v, found := l.cfg.PerPlatformRPS[platform]; found && v > 0 {
			rps = v
		}
		b = newBucket(rps)
		l.buckets[platform] = b
	}
	l.mu.Unlock()
	return b.allow()
}
