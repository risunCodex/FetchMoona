package telegram

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const redisGuestQuotaPrefix = "fetchmoona:telegram:guest-quota:"

var reserveGuestQuotaScript = redis.NewScript(`
local used = redis.call('INCR', KEYS[1])
if used == 1 then redis.call('PEXPIRE', KEYS[1], ARGV[1]) end
if used > tonumber(ARGV[2]) then
  redis.call('DECR', KEYS[1])
  return {-1}
end
return {tonumber(ARGV[2]) - used}
`)

// RedisGuestQuotaStore provides the bounded unlinked Telegram quota with an
// atomic Redis counter, so multiple production replicas share one entitlement.
type RedisGuestQuotaStore struct {
	client redis.UniversalClient
	limit  int
	now    func() time.Time
}

func NewRedisGuestQuotaStore(ctx context.Context, redisURL string, limit int) (*RedisGuestQuotaStore, error) {
	if strings.TrimSpace(redisURL) == "" {
		return nil, fmt.Errorf("telegram: Redis URL is required for guest quota")
	}
	if limit <= 0 {
		return nil, fmt.Errorf("telegram: guest quota limit must be positive")
	}
	options, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("telegram: parse guest quota Redis URL: %w", err)
	}
	client := redis.NewClient(options)
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("telegram: guest quota Redis unavailable: %w", err)
	}
	return &RedisGuestQuotaStore{client: client, limit: limit, now: time.Now}, nil
}

func (s *RedisGuestQuotaStore) Close() error {
	return s.client.Close()
}

func (s *RedisGuestQuotaStore) Reserve(ctx context.Context, telegramUserID int64) (Quota, error) {
	if telegramUserID <= 0 {
		return Quota{}, ErrAccountUnavailable
	}
	key, resetAt, ttl := s.keyAndReset(telegramUserID)
	remaining, err := reserveGuestQuotaScript.Run(ctx, s.client, []string{key}, ttl.Milliseconds(), s.limit).Int64Slice()
	if err != nil {
		return Quota{}, fmt.Errorf("telegram: reserve Redis guest quota: %w", err)
	}
	if len(remaining) != 1 {
		return Quota{}, fmt.Errorf("telegram: invalid Redis guest quota response")
	}
	if remaining[0] < 0 {
		return Quota{Remaining: 0, ResetAt: resetAt}, ErrQuotaExceeded
	}
	return Quota{Remaining: int(remaining[0]), ResetAt: resetAt}, nil
}

func (s *RedisGuestQuotaStore) Status(ctx context.Context, telegramUserID int64) (Quota, error) {
	if telegramUserID <= 0 {
		return Quota{}, ErrAccountUnavailable
	}
	key, resetAt, _ := s.keyAndReset(telegramUserID)
	used, err := s.client.Get(ctx, key).Int()
	if err == redis.Nil {
		used = 0
	} else if err != nil {
		return Quota{}, fmt.Errorf("telegram: read Redis guest quota: %w", err)
	}
	if used < 0 || used > s.limit {
		return Quota{}, fmt.Errorf("telegram: corrupt Redis guest quota state")
	}
	return Quota{Remaining: s.limit - used, ResetAt: resetAt}, nil
}

func (s *RedisGuestQuotaStore) keyAndReset(telegramUserID int64) (string, time.Time, time.Duration) {
	now := s.now().UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	resetAt := day.AddDate(0, 0, 1)
	return fmt.Sprintf("%s%d:%s", redisGuestQuotaPrefix, telegramUserID, day.Format("20060102")), resetAt, resetAt.Sub(now)
}

var _ GuestQuotaStore = (*RedisGuestQuotaStore)(nil)
