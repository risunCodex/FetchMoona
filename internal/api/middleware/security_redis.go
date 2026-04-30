package middleware

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

type HybridNonceStore struct {
	redis    *redis.Client
	fallback *inMemoryNonceStore
	mu       sync.Mutex
	degraded bool
	logger   *slog.Logger
	done     chan struct{}
}

func NewHybridNonceStore(redisURL string, cleanupEvery time.Duration, logger *slog.Logger) WebNonceStore {
	h := &HybridNonceStore{
		fallback: NewInMemoryNonceStore().(*inMemoryNonceStore),
		logger:   logger,
		done:     make(chan struct{}),
	}
	if cleanupEvery > 0 {
		h.fallback.cleanupEvery = cleanupEvery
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
			logger.Warn("Failed to parse Redis URL for nonce store, using in-memory only", "error", err)
		}
	}

	return h
}

func (h *HybridNonceStore) Reserve(nonce string, expiresAt time.Time) bool {
	// Try Redis first if not degraded
	if h.redis != nil && !h.isDegraded() {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		ttl := time.Until(expiresAt)
		if ttl <= 0 {
			return false
		}
		ok, err := h.redis.SetNX(ctx, "nonce:"+nonce, "1", ttl).Result()
		if err == nil {
			return ok
		}

		h.markDegraded()
	}

	// Fallback to in-memory
	return h.fallback.Reserve(nonce, expiresAt)
}

func (h *HybridNonceStore) healthCheck() {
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

// Close stops the health check goroutine and closes the Redis client.
func (h *HybridNonceStore) Close() {
	close(h.done)
	if h.redis != nil {
		h.redis.Close()
	}
}

func (h *HybridNonceStore) isDegraded() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.degraded
}

func (h *HybridNonceStore) markDegraded() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.degraded {
		h.degraded = true
		if h.logger != nil {
			h.logger.Warn("Nonce store degraded to in-memory mode")
		}
	}
}

func (h *HybridNonceStore) clearDegraded() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.degraded {
		h.degraded = false
		if h.logger != nil {
			h.logger.Info("Nonce store recovered to Redis mode")
		}
	}
}
