package services

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/bot/config"

	"github.com/redis/go-redis/v9"
)

type RateLimitService struct {
	redis  *redis.Client
	cfg    *config.Config
	mu     sync.Mutex
	memory map[string]memoryRateLimit
}

type memoryRateLimit struct {
	count     int64
	expiresAt time.Time
}

func NewRateLimitService(cfg *config.Config) *RateLimitService {
	service := &RateLimitService{
		cfg:    cfg,
		memory: make(map[string]memoryRateLimit),
	}

	redisURL := strings.TrimSpace(cfg.RedisURL)
	if redisURL == "" {
		return service
	}

	var opts *redis.Options
	if strings.HasPrefix(redisURL, "redis://") || strings.HasPrefix(redisURL, "rediss://") {
		parsed, err := redis.ParseURL(redisURL)
		if err != nil {
			return service
		}
		opts = parsed
	} else {
		opts = &redis.Options{Addr: redisURL}
	}

	if cfg.RedisPassword != "" {
		opts.Password = cfg.RedisPassword
	}

	service.redis = redis.NewClient(opts)
	return service
}

func (s *RateLimitService) Check(ctx context.Context, telegramID int64, tier string) (bool, int, error) {
	limit := 10 // free
	if tier == "premium" {
		limit = 100
	} else if tier == "premium_plus" {
		limit = 500
	}

	key := fmt.Sprintf("bot:ratelimit:%d:daily", telegramID)
	if s.redis == nil {
		return s.checkMemory(key, limit)
	}

	count, err := s.redis.Incr(ctx, key).Result()
	if err != nil {
		return false, 0, err
	}

	if count == 1 {
		s.redis.Expire(ctx, key, 24*time.Hour)
	}

	remaining := limit - int(count) + 1
	if remaining < 0 {
		remaining = 0
	}

	return count <= int64(limit), remaining, nil
}

func (s *RateLimitService) checkMemory(key string, limit int) (bool, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	entry := s.memory[key]
	if entry.expiresAt.IsZero() || !now.Before(entry.expiresAt) {
		entry = memoryRateLimit{expiresAt: now.Add(24 * time.Hour)}
	}
	entry.count++
	s.memory[key] = entry

	remaining := limit - int(entry.count) + 1
	if remaining < 0 {
		remaining = 0
	}

	return entry.count <= int64(limit), remaining, nil
}
