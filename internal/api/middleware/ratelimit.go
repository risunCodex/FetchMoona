package middleware

import (
	"context"
	"hash/fnv"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const shardCount = 64

type rateShard struct {
	mu      sync.Mutex
	buckets map[string]*rateBucket
}

type RateLimiter struct {
	shards [shardCount]rateShard
	rate   float64
	burst  float64
	now    func() time.Time
	stop   chan struct{}
}

type rateBucket struct {
	tokens float64
	last   time.Time
}

func NewRateLimiter(rate float64, burst int) *RateLimiter {
	if rate <= 0 || burst <= 0 {
		return nil
	}
	l := &RateLimiter{
		rate:  rate,
		burst: float64(burst),
		now:   time.Now,
		stop:  make(chan struct{}),
	}
	for i := range l.shards {
		l.shards[i].buckets = make(map[string]*rateBucket)
	}
	go l.cleanup()
	return l
}

func (l *RateLimiter) shard(key string) *rateShard {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return &l.shards[h.Sum32()%shardCount]
}

func (l *RateLimiter) cleanup() {
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			l.evictStale(time.Hour)
		case <-l.stop:
			return
		}
	}
}

func (l *RateLimiter) evictStale(maxAge time.Duration) {
	now := l.now()
	for i := range l.shards {
		shard := &l.shards[i]
		shard.mu.Lock()
		for key, bucket := range shard.buckets {
			if now.Sub(bucket.last) > maxAge {
				delete(shard.buckets, key)
			}
		}
		shard.mu.Unlock()
	}
}

func (l *RateLimiter) Stop() {
	if l != nil && l.stop != nil {
		close(l.stop)
	}
}

func (l *RateLimiter) Allow(key string) bool {
	allowed, _ := l.AllowWithRetry(key)
	return allowed
}

func (l *RateLimiter) AllowWithRetry(key string) (bool, time.Duration) {
	if l == nil {
		return true, 0
	}
	if key == "" {
		key = "anonymous"
	}

	shard := l.shard(key)
	shard.mu.Lock()
	defer shard.mu.Unlock()

	now := l.now()
	bucket := shard.buckets[key]
	if bucket == nil {
		shard.buckets[key] = &rateBucket{tokens: l.burst - 1, last: now}
		return true, 0
	}

	elapsed := now.Sub(bucket.last).Seconds()
	if elapsed > 0 {
		bucket.tokens += elapsed * l.rate
		if bucket.tokens > l.burst {
			bucket.tokens = l.burst
		}
		bucket.last = now
	}
	if bucket.tokens < 1 {
		if l.rate <= 0 {
			return false, time.Second
		}
		needed := 1 - bucket.tokens
		waitSeconds := needed / l.rate
		wait := time.Duration(math.Ceil(waitSeconds * float64(time.Second)))
		if wait < time.Second {
			wait = time.Second
		}
		return false, wait
	}
	bucket.tokens--
	return true, 0
}

func RateLimit(limiter *RateLimiter, keyFn func(*http.Request) string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if limiter == nil {
				next.ServeHTTP(w, r)
				return
			}
			key := ""
			if keyFn != nil {
				key = keyFn(r)
			}
			if key == "" {
				key = clientKey(r)
			}
			if allowed, wait := limiter.AllowWithRetry(key); !allowed {
				seconds := int(math.Ceil(wait.Seconds()))
				if seconds < 1 {
					seconds = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(seconds))
				http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func clientKey(r *http.Request) string {
	if userID := strings.TrimSpace(UserIDFromContext(r.Context())); userID != "" {
		return "user:" + userID
	}
	if apiKeyID := strings.TrimSpace(APIKeyIDFromContext(r.Context())); apiKeyID != "" {
		return "api_key:" + apiKeyID
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return "ip:" + host
	}
	return "ip:" + r.RemoteAddr
}

// --- Hybrid Redis Rate Limiter ---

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
