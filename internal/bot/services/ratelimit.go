package services

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/bot/models"
	"fetchmoona/internal/usage"
)

type RateLimitService struct {
	client       RedisCommander
	usageSvc     usage.UsageService
	waitSeconds  int
	mu           sync.Mutex
	memory       map[string]memoryRateLimit
	rulesCache   map[string]int
	rulesCacheExp time.Time
	rulesMu      sync.RWMutex
}

type memoryRateLimit struct {
	count     int64
	expiresAt time.Time
}

func NewRateLimitService(client RedisCommander, usageSvc usage.UsageService) *RateLimitService {
	return &RateLimitService{
		client:      client,
		usageSvc:    usageSvc,
		waitSeconds: loadFreeWaitSeconds(),
		memory:      make(map[string]memoryRateLimit),
		rulesCache:  make(map[string]int),
	}
}

func (s *RateLimitService) Check(ctx context.Context, telegramID int64, plan string) (bool, int, error) {
	limit, windowSeconds := s.resolveBotLimit(ctx, plan)

	key := fmt.Sprintf("bot:ratelimit:%d:%d", telegramID, windowSeconds)
	if s.client == nil {
		return s.checkMemory(key, limit, windowSeconds)
	}
	return s.checkRedis(ctx, key, limit, windowSeconds)
}

func (s *RateLimitService) checkRedis(ctx context.Context, key string, limit int, windowSeconds int) (bool, int, error) {
	count, err := s.client.Incr(ctx, key).Result()
	if err != nil {
		return s.checkMemory(key, limit, windowSeconds)
	}
	if count == 1 {
		_ = s.client.Expire(ctx, key, time.Duration(windowSeconds)*time.Second).Err()
	}
	remaining := limit - int(count) + 1
	if remaining < 0 {
		remaining = 0
	}
	return count <= int64(limit), remaining, nil
}

func (s *RateLimitService) checkMemory(key string, limit int, windowSeconds int) (bool, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	for existingKey, existingEntry := range s.memory {
		if !existingEntry.expiresAt.IsZero() && !now.Before(existingEntry.expiresAt) {
			delete(s.memory, existingKey)
		}
	}
	entry := s.memory[key]
	if entry.expiresAt.IsZero() || !now.Before(entry.expiresAt) {
		entry = memoryRateLimit{expiresAt: now.Add(time.Duration(windowSeconds) * time.Second)}
	}
	entry.count++
	s.memory[key] = entry

	remaining := limit - int(entry.count) + 1
	if remaining < 0 {
		remaining = 0
	}

	return entry.count <= int64(limit), remaining, nil
}

func (s *RateLimitService) FreeWaitDuration() time.Duration {
	if s == nil || s.waitSeconds <= 0 {
		return 0
	}
	return time.Duration(s.waitSeconds) * time.Second
}

func (s *RateLimitService) DelayForPlan(ctx context.Context, plan string) error {
	if s == nil || !strings.EqualFold(plan, "free") {
		return nil
	}
	wait := s.FreeWaitDuration()
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *RateLimitService) resolveBotLimit(ctx context.Context, plan string) (int, int) {
	role := roleFromPlan(plan)
	defaultLimit := 10
	switch role {
	case "premium":
		defaultLimit = 100
	case "vip", "admin":
		defaultLimit = 500
	}
	defaultWindow := 24 * 60 * 60
	if s == nil || s.usageSvc == nil || !s.usageSvc.Enabled() {
		return defaultLimit, defaultWindow
	}

	s.rulesMu.RLock()
	if time.Now().Before(s.rulesCacheExp) {
		if cached, ok := s.rulesCache[role]; ok {
			s.rulesMu.RUnlock()
			return cached, defaultWindow
		}
	}
	s.rulesMu.RUnlock()

	rules, err := s.usageSvc.RateLimitRules(ctx)
	if err != nil {
		return defaultLimit, defaultWindow
	}

	newCache := make(map[string]int)
	for _, rule := range rules {
		if strings.TrimSpace(rule.RoutePattern) != "/bot/download" {
			continue
		}
		if rule.MaxRequests <= 0 || rule.WindowSeconds <= 0 {
			continue
		}
		newCache[strings.ToLower(strings.TrimSpace(rule.RoleName))] = rule.MaxRequests
	}

	s.rulesMu.Lock()
	s.rulesCache = newCache
	s.rulesCacheExp = time.Now().Add(30 * time.Second)
	s.rulesMu.Unlock()

	if cached, ok := newCache[role]; ok {
		return cached, defaultWindow
	}
	return defaultLimit, defaultWindow
}

func roleFromPlan(plan string) string {
	switch strings.ToLower(strings.TrimSpace(plan)) {
	case models.RoleAdmin:
		return "admin"
	case models.PlanPremium:
		return "premium"
	case models.PlanVIP:
		return "vip"
	default:
		return "free"
	}
}

func loadFreeWaitSeconds() int {
	raw := strings.TrimSpace(strings.Trim(strings.TrimSpace(getSystemConfigEnv("fetchmoona.bot.free_wait_seconds")), `"`))
	if raw == "" {
		return 5
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds < 0 {
		return 5
	}
	if seconds > 30 {
		return 30
	}
	return seconds
}

func getSystemConfigEnv(key string) string {
	envKey := "SYSTEM_CONFIG_" + strings.NewReplacer(".", "_", "-", "_").Replace(strings.ToUpper(strings.TrimSpace(key)))
	return os.Getenv(envKey)
}
