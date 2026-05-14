package services

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/bot/config"
	"fetchmoona/internal/bot/models"
	"fetchmoona/internal/usage"
)

type RateLimitService struct {
	httpClient   *http.Client
	usageSvc     usage.UsageService
	upstashURL   string
	upstashToken string
	waitSeconds  int
	mu           sync.Mutex
	memory       map[string]memoryRateLimit
}

type memoryRateLimit struct {
	count     int64
	expiresAt time.Time
}

type upstashResult struct {
	Result int64 `json:"result"`
}

func NewRateLimitService(cfg *config.Config, usageSvc usage.UsageService) *RateLimitService {
	service := &RateLimitService{
		httpClient:   &http.Client{Timeout: 10 * time.Second},
		usageSvc:     usageSvc,
		upstashURL:   strings.TrimRight(strings.TrimSpace(cfg.UpstashRedisURL), "/"),
		upstashToken: strings.TrimSpace(cfg.UpstashRedisToken),
		waitSeconds:  loadFreeWaitSeconds(),
		memory:       make(map[string]memoryRateLimit),
	}
	if service.upstashURL == "" || service.upstashToken == "" {
		service.upstashURL = ""
		service.upstashToken = ""
	}
	return service
}

func (s *RateLimitService) Check(ctx context.Context, telegramID int64, plan string) (bool, int, error) {
	limit, windowSeconds := s.resolveBotLimit(ctx, plan)

	key := fmt.Sprintf("bot:ratelimit:%d:%d", telegramID, windowSeconds)
	if s.upstashURL == "" || s.upstashToken == "" {
		return s.checkMemory(key, limit, windowSeconds)
	}
	return s.checkUpstash(ctx, key, limit, windowSeconds)
}

func (s *RateLimitService) checkUpstash(ctx context.Context, key string, limit int, windowSeconds int) (bool, int, error) {
	count, err := s.upstashIncr(ctx, key)
	if err != nil {
		return s.checkMemory(key, limit, windowSeconds)
	}
	if count == 1 {
		_ = s.upstashExpire(ctx, key, int64(windowSeconds))
	}
	remaining := limit - int(count) + 1
	if remaining < 0 {
		remaining = 0
	}
	return count <= int64(limit), remaining, nil
}

func (s *RateLimitService) upstashIncr(ctx context.Context, key string) (int64, error) {
	return s.upstashCommand(ctx, []any{"INCR", key})
}

func (s *RateLimitService) upstashExpire(ctx context.Context, key string, seconds int64) error {
	_, err := s.upstashCommand(ctx, []any{"EXPIRE", key, seconds})
	return err
}

func (s *RateLimitService) upstashCommand(ctx context.Context, command []any) (int64, error) {
	payload, err := json.Marshal(command)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.upstashURL, bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+s.upstashToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("upstash status %d", resp.StatusCode)
	}
	var result upstashResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return 0, err
	}
	return result.Result, nil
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
	rules, err := s.usageSvc.RateLimitRules(ctx)
	if err != nil {
		return defaultLimit, defaultWindow
	}
	for _, rule := range rules {
		if strings.TrimSpace(rule.RoutePattern) != "/bot/download" {
			continue
		}
		if strings.ToLower(strings.TrimSpace(rule.RoleName)) != role {
			continue
		}
		if rule.MaxRequests <= 0 || rule.WindowSeconds <= 0 {
			continue
		}
		return rule.MaxRequests, rule.WindowSeconds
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
