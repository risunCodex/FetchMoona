package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const redisCallbackPrefix = "fetchmoona:telegram:callback:"

var consumeCallbackScript = redis.NewScript(`
local value = redis.call('GET', KEYS[1])
if not value then return {0} end
local owner = string.match(value, '"owner":(%-?%d+)')
if owner ~= ARGV[1] then return {1} end
redis.call('DEL', KEYS[1])
return {2, value}
`)

type redisCallbackRecord struct {
	Owner  int64          `json:"owner"`
	Action CallbackAction `json:"action"`
}

// RedisCallbackStore atomically binds callback tokens to one Telegram user and
// deletes each successfully consumed token. It is safe across bot replicas.
type RedisCallbackStore struct {
	client redis.UniversalClient
	ttl    time.Duration
}

// NewRedisCallbackStore validates Redis availability before the production bot
// declares readiness. The caller owns Close through the returned client lifecycle.
func NewRedisCallbackStore(ctx context.Context, redisURL string, ttl time.Duration) (*RedisCallbackStore, error) {
	if strings.TrimSpace(redisURL) == "" {
		return nil, fmt.Errorf("telegram: Redis URL is required")
	}
	if ttl <= 0 || ttl > 24*time.Hour {
		return nil, fmt.Errorf("telegram: callback TTL must be between 1ns and 24h")
	}
	options, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("telegram: parse Redis URL: %w", err)
	}
	client := redis.NewClient(options)
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("telegram: Redis unavailable: %w", err)
	}
	return &RedisCallbackStore{client: client, ttl: ttl}, nil
}

// Close releases the Redis connection pool.
func (s *RedisCallbackStore) Close() error {
	return s.client.Close()
}

// Issue stores a minimal owner-bound callback action with an expiring TTL.
func (s *RedisCallbackStore) Issue(ctx context.Context, ownerTelegramUserID int64, action CallbackAction) (string, error) {
	if ownerTelegramUserID <= 0 {
		return "", fmt.Errorf("telegram: callback owner is required")
	}
	if err := validateCallbackAction(action); err != nil {
		return "", err
	}
	token, err := newCallbackToken()
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(redisCallbackRecord{Owner: ownerTelegramUserID, Action: action})
	if err != nil {
		return "", fmt.Errorf("telegram: encode callback state: %w", err)
	}
	if err := s.client.Set(ctx, redisCallbackPrefix+token, payload, s.ttl).Err(); err != nil {
		return "", fmt.Errorf("telegram: store callback state: %w", err)
	}
	return token, nil
}

// Consume atomically verifies token ownership and removes it before returning
// the action, preventing replay even across concurrent bot replicas.
func (s *RedisCallbackStore) Consume(ctx context.Context, ownerTelegramUserID int64, token string) (CallbackAction, error) {
	if ownerTelegramUserID <= 0 || token == "" {
		return CallbackAction{}, ErrCallbackOwner
	}
	result, err := consumeCallbackScript.Run(ctx, s.client, []string{redisCallbackPrefix + token}, ownerTelegramUserID).StringSlice()
	if err != nil {
		return CallbackAction{}, fmt.Errorf("telegram: consume callback state: %w", err)
	}
	if len(result) == 0 {
		return CallbackAction{}, ErrCallbackReplay
	}
	switch result[0] {
	case "0":
		return CallbackAction{}, ErrCallbackReplay
	case "1":
		return CallbackAction{}, ErrCallbackOwner
	case "2":
		if len(result) != 2 {
			return CallbackAction{}, fmt.Errorf("telegram: corrupt callback script response")
		}
		var record redisCallbackRecord
		if err := json.Unmarshal([]byte(result[1]), &record); err != nil {
			return CallbackAction{}, fmt.Errorf("telegram: decode callback state: %w", err)
		}
		if record.Owner != ownerTelegramUserID || validateCallbackAction(record.Action) != nil {
			return CallbackAction{}, fmt.Errorf("telegram: corrupt callback state")
		}
		return record.Action, nil
	default:
		return CallbackAction{}, fmt.Errorf("telegram: unknown callback script response")
	}
}

var _ CallbackStore = (*RedisCallbackStore)(nil)
