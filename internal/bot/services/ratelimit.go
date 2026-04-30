package services

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/bot/config"
	"fetchmoona/internal/bot/models"
)

type RateLimitService struct {
	cfg          *config.Config
	httpClient   *http.Client
	upstashURL   string
	upstashToken string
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

func NewRateLimitService(cfg *config.Config) *RateLimitService {
	service := &RateLimitService{
		cfg:          cfg,
		httpClient:   &http.Client{Timeout: 10 * time.Second},
		upstashURL:   strings.TrimRight(strings.TrimSpace(cfg.UpstashRedisURL), "/"),
		upstashToken: strings.TrimSpace(cfg.UpstashRedisToken),
		memory:       make(map[string]memoryRateLimit),
	}
	if service.upstashURL == "" || service.upstashToken == "" {
		service.upstashURL = ""
		service.upstashToken = ""
	}
	return service
}

func (s *RateLimitService) Check(ctx context.Context, telegramID int64, tier string) (bool, int, error) {
	limit := 10
	switch tier {
	case models.TierPremium:
		limit = 100
	case models.TierPremiumPlus:
		limit = 500
	}

	key := fmt.Sprintf("bot:ratelimit:%d:daily", telegramID)
	if s.upstashURL == "" || s.upstashToken == "" {
		return s.checkMemory(key, limit)
	}
	return s.checkUpstash(ctx, key, limit)
}

func (s *RateLimitService) checkUpstash(ctx context.Context, key string, limit int) (bool, int, error) {
	count, err := s.upstashIncr(ctx, key)
	if err != nil {
		return s.checkMemory(key, limit)
	}
	if count == 1 {
		_ = s.upstashExpire(ctx, key, int64((24 * time.Hour).Seconds()))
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

func (s *RateLimitService) checkMemory(key string, limit int) (bool, int, error) {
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
