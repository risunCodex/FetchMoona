package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	botconfig "fetchmoona/internal/bot/config"

	"github.com/redis/go-redis/v9"
)

type redisCommander interface {
	HSet(ctx context.Context, key string, values ...interface{}) *redis.IntCmd
	HGet(ctx context.Context, key, field string) *redis.StringCmd
	Expire(ctx context.Context, key string, expiration time.Duration) *redis.BoolCmd
	Close() error
}

type BotSessionStore interface {
	SaveDownloadChoice(ctx context.Context, telegramID int64, token string, choice DownloadChoice, ttl time.Duration) error
	GetDownloadChoice(ctx context.Context, telegramID int64, token string) (*DownloadChoice, error)
	Close() error
}

type RedisBotSessionStore struct {
	client redisCommander
}

func NewRedisBotSessionStore(cfg *botconfig.Config) (*RedisBotSessionStore, error) {
	client, err := newRedisClient(cfg.BotRedisURL)
	if err != nil {
		return nil, err
	}
	return &RedisBotSessionStore{client: client}, nil
}

func newRedisClient(rawURL string) (*redis.Client, error) {
	address := strings.TrimSpace(rawURL)
	if address == "" {
		return nil, fmt.Errorf("missing BOT_REDIS_URL")
	}

	var (
		opts *redis.Options
		err  error
	)
	if strings.Contains(address, "://") {
		opts, err = redis.ParseURL(address)
		if err != nil {
			return nil, fmt.Errorf("parse BOT_REDIS_URL: %w", err)
		}
	} else {
		opts = &redis.Options{Addr: address}
	}

	return redis.NewClient(opts), nil
}

func (s *RedisBotSessionStore) SaveDownloadChoice(ctx context.Context, telegramID int64, token string, choice DownloadChoice, ttl time.Duration) error {
	payload, err := json.Marshal(choice)
	if err != nil {
		return err
	}
	key := downloadChoiceKey(telegramID)
	if err := s.client.HSet(ctx, key, token, payload).Err(); err != nil {
		return err
	}
	if ttl > 0 {
		if err := s.client.Expire(ctx, key, ttl).Err(); err != nil {
			return err
		}
	}
	return nil
}

func (s *RedisBotSessionStore) GetDownloadChoice(ctx context.Context, telegramID int64, token string) (*DownloadChoice, error) {
	raw, err := s.client.HGet(ctx, downloadChoiceKey(telegramID), token).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, fmt.Errorf("download choice not found")
		}
		return nil, err
	}
	var choice DownloadChoice
	if err := json.Unmarshal(raw, &choice); err != nil {
		return nil, err
	}
	return &choice, nil
}

func (s *RedisBotSessionStore) Close() error {
	if s == nil || s.client == nil {
		return nil
	}
	return s.client.Close()
}

func downloadChoiceKey(telegramID int64) string {
	return fmt.Sprintf("bot:session:download-choice:%d", telegramID)
}
