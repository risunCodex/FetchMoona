package middleware

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

type HybridRateLimiter struct {
	redis     *redis.Client
	fallback  *RateLimiter
	mu        sync.Mutex
	degraded  bool
	lastCheck time.Time
	nowFn     func() time.Time
	rate      float64
	burst     int
	logger    *slog.Logger
	done      chan struct{}
}

func NewHybridRateLimiter(redisURL string, rate float64, burst int, logger *slog.Logger) *HybridRateLimiter {
	h := &HybridRateLimiter{
		fallback: NewRateLimiter(rate, burst),
		nowFn:    time.Now,
		rate:     rate,
		burst:    burst,
		logger:   logger,
		done:     make(chan struct{}),
	}

	if redisURL != "" {
		opts, err := redis.ParseURL(redisURL)
		if err == nil {
			opts.DialTimeout = 100 * time.Millisecond
			opts.ReadTimeout = 50 * time.Millisecond
			opts.WriteTimeout = 50 * time.Millisecond
			h.redis = redis.NewClient(opts)
			go h.healthCheck()
		} else if logger != nil {
			logger.Warn("Failed to parse Redis URL, using in-memory only", "error", err)
		}
	}

	return h
}

func (h *HybridRateLimiter) AllowWithRetry(key string) (bool, time.Duration) {
	// Try Redis first if not degraded
	if h.redis != nil && !h.isDegraded() {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		allowed, wait, err := h.allowRedis(ctx, key)
		if err == nil {
			return allowed, wait
		}

		h.markDegraded()
	}

	// Fallback to in-memory
	return h.fallback.AllowWithRetry(key)
}

func (h *HybridRateLimiter) allowRedis(ctx context.Context, key string) (bool, time.Duration, error) {
	redisKey := "rl:" + key

	pipe := h.redis.Pipeline()
	incr := pipe.Incr(ctx, redisKey)
	ttl := pipe.TTL(ctx, redisKey)

	_, err := pipe.Exec(ctx)
	if err != nil {
		return false, 0, err
	}

	count := incr.Val()
	remaining := ttl.Val()

	// Set expiry on first request
	if count == 1 {
		h.redis.Expire(ctx, redisKey, time.Minute)
		remaining = time.Minute
	}

	if count > int64(h.burst) {
		return false, remaining, nil
	}

	return true, 0, nil
}

func (h *HybridRateLimiter) healthCheck() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	consecutiveSuccesses := 0

	for {
		select {
		case <-h.done:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			err := h.redis.Ping(ctx).Err()
			cancel()

			if err == nil {
				consecutiveSuccesses++
				if consecutiveSuccesses >= 3 && h.isDegraded() {
					h.clearDegraded()
					consecutiveSuccesses = 0
				}
			} else {
				consecutiveSuccesses = 0
			}
		}
	}
}

func (h *HybridRateLimiter) isDegraded() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.degraded
}

func (h *HybridRateLimiter) markDegraded() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.degraded {
		h.degraded = true
		if h.logger != nil {
			h.logger.Warn("Rate limiter degraded to in-memory mode")
		}
	}
}

func (h *HybridRateLimiter) clearDegraded() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.degraded {
		h.degraded = false
		if h.logger != nil {
			h.logger.Info("Rate limiter recovered to Redis mode")
		}
	}
}

func (h *HybridRateLimiter) Stop() {
	close(h.done)
	if h.redis != nil {
		h.redis.Close()
	}
	h.fallback.Stop()
}
