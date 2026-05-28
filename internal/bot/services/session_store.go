package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	botconfig "fetchmoona/internal/bot/config"

	"github.com/redis/go-redis/v9"
)

type RedisCommander interface {
	HSet(ctx context.Context, key string, values ...interface{}) *redis.IntCmd
	HGet(ctx context.Context, key, field string) *redis.StringCmd
	Expire(ctx context.Context, key string, expiration time.Duration) *redis.BoolCmd
	Incr(ctx context.Context, key string) *redis.IntCmd
	Ping(ctx context.Context) *redis.StatusCmd
	Close() error
}

type BotSessionStore interface {
	SaveDownloadChoice(ctx context.Context, telegramID int64, token string, choice DownloadChoice, ttl time.Duration) error
	GetDownloadChoice(ctx context.Context, telegramID int64, token string) (*DownloadChoice, error)
	Close() error
}

// ---------------------------------------------------------------------------
// Redis-backed session store (primary)
// ---------------------------------------------------------------------------

type RedisBotSessionStore struct {
	client RedisCommander
}

func NewRedisBotSessionStore(cfg *botconfig.Config) (*RedisBotSessionStore, error) {
	client, err := NewRedisClient(cfg.BotRedisURL)
	if err != nil {
		return nil, err
	}
	return &RedisBotSessionStore{client: client}, nil
}

func NewRedisClient(rawURL string) (*redis.Client, error) {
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

// ---------------------------------------------------------------------------
// In-memory LRU session store (fallback)
// ---------------------------------------------------------------------------

const defaultMaxMemoryEntries = 10_000

type sessionEntry struct {
	data      []byte
	expiresAt time.Time
}

type inMemorySessionStore struct {
	mu      sync.RWMutex
	entries map[string]sessionEntry
	order   []string // LRU order: most recently used at end
	maxSize int
}

func newInMemorySessionStore() *inMemorySessionStore {
	return &inMemorySessionStore{
		entries: make(map[string]sessionEntry),
		order:   make([]string, 0, 256),
		maxSize: defaultMaxMemoryEntries,
	}
}

func (m *inMemorySessionStore) SaveDownloadChoice(_ context.Context, telegramID int64, token string, choice DownloadChoice, ttl time.Duration) error {
	payload, err := json.Marshal(choice)
	if err != nil {
		return err
	}
	key := memoryKey(telegramID, token)
	exp := time.Now().Add(ttl)
	if ttl <= 0 {
		exp = time.Now().Add(30 * time.Minute)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Evict expired entries lazily (up to 100 per write to avoid long locks)
	m.evictExpiredLocked(100)

	// Evict LRU if at capacity
	for len(m.entries) >= m.maxSize && len(m.order) > 0 {
		oldest := m.order[0]
		m.order = m.order[1:]
		delete(m.entries, oldest)
	}

	// Remove from order if already present (will re-add at end)
	if _, exists := m.entries[key]; exists {
		m.removeFromOrderLocked(key)
	}

	m.entries[key] = sessionEntry{data: payload, expiresAt: exp}
	m.order = append(m.order, key)
	return nil
}

func (m *inMemorySessionStore) GetDownloadChoice(_ context.Context, telegramID int64, token string) (*DownloadChoice, error) {
	key := memoryKey(telegramID, token)

	m.mu.Lock()
	defer m.mu.Unlock()

	entry, ok := m.entries[key]
	if !ok {
		return nil, fmt.Errorf("download choice not found")
	}
	if time.Now().After(entry.expiresAt) {
		delete(m.entries, key)
		m.removeFromOrderLocked(key)
		return nil, fmt.Errorf("download choice not found")
	}

	// Move to end (most recently used)
	m.removeFromOrderLocked(key)
	m.order = append(m.order, key)

	var choice DownloadChoice
	if err := json.Unmarshal(entry.data, &choice); err != nil {
		return nil, err
	}
	return &choice, nil
}

func (m *inMemorySessionStore) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries = make(map[string]sessionEntry)
	m.order = nil
	return nil
}

func (m *inMemorySessionStore) evictExpiredLocked(limit int) {
	now := time.Now()
	evicted := 0
	for i := 0; i < len(m.order) && evicted < limit; {
		k := m.order[i]
		if e, ok := m.entries[k]; ok && now.After(e.expiresAt) {
			delete(m.entries, k)
			m.order = append(m.order[:i], m.order[i+1:]...)
			evicted++
		} else {
			i++
		}
	}
}

func (m *inMemorySessionStore) removeFromOrderLocked(key string) {
	for i, k := range m.order {
		if k == key {
			m.order = append(m.order[:i], m.order[i+1:]...)
			return
		}
	}
}

func memoryKey(telegramID int64, token string) string {
	return fmt.Sprintf("%d:%s", telegramID, token)
}

// ---------------------------------------------------------------------------
// Hybrid session store (Redis primary + in-memory fallback)
// ---------------------------------------------------------------------------

type HybridBotSessionStore struct {
	redis    *RedisBotSessionStore
	fallback *inMemorySessionStore
	mu       sync.Mutex
	degraded bool
	logger   *slog.Logger
	done     chan struct{}
}

// NewHybridBotSessionStore creates a session store that uses Redis as primary
// and falls back to an in-memory LRU store when Redis is unavailable.
// If redisURL is empty, returns a pure in-memory store.
func NewHybridBotSessionStore(cfg *botconfig.Config, logger *slog.Logger) BotSessionStore {
	fallback := newInMemorySessionStore()

	if strings.TrimSpace(cfg.BotRedisURL) == "" {
		if logger != nil {
			logger.Warn("BOT_REDIS_URL not set, bot session store using in-memory only")
		}
		return fallback
	}

	client, err := NewRedisClient(cfg.BotRedisURL)
	if err != nil {
		if logger != nil {
			logger.Warn("Failed to create Redis client for session store, using in-memory only", "error", err)
		}
		return fallback
	}

	return NewHybridBotSessionStoreWithClient(client, fallback, logger)
}

// NewHybridBotSessionStoreWithClient creates a hybrid session store using a
// pre-existing Redis client. The caller is responsible for closing the client.
func NewHybridBotSessionStoreWithClient(client RedisCommander, fallback *inMemorySessionStore, logger *slog.Logger) BotSessionStore {
	if client == nil {
		if logger != nil {
			logger.Warn("nil Redis client, bot session store using in-memory only")
		}
		if fallback == nil {
			return newInMemorySessionStore()
		}
		return fallback
	}
	if fallback == nil {
		fallback = newInMemorySessionStore()
	}

	redisStore := &RedisBotSessionStore{client: client}

	h := &HybridBotSessionStore{
		redis:    redisStore,
		fallback: fallback,
		logger:   logger,
		done:     make(chan struct{}),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	err := redisStore.client.Ping(ctx).Err()
	cancel()
	if err != nil {
		h.markDegraded()
	}

	go h.healthCheck()
	return h
}

func (h *HybridBotSessionStore) SaveDownloadChoice(ctx context.Context, telegramID int64, token string, choice DownloadChoice, ttl time.Duration) error {
	if h.redis != nil && !h.isDegraded() {
		err := h.redis.SaveDownloadChoice(ctx, telegramID, token, choice, ttl)
		if err == nil {
			return nil
		}
		h.markDegraded()
	}
	return h.fallback.SaveDownloadChoice(ctx, telegramID, token, choice, ttl)
}

func (h *HybridBotSessionStore) GetDownloadChoice(ctx context.Context, telegramID int64, token string) (*DownloadChoice, error) {
	if h.redis != nil && !h.isDegraded() {
		choice, err := h.redis.GetDownloadChoice(ctx, telegramID, token)
		if err == nil {
			return choice, nil
		}
		// If it's a "not found" error, that's not a Redis failure
		if strings.Contains(err.Error(), "not found") {
			return nil, err
		}
		h.markDegraded()
	}
	return h.fallback.GetDownloadChoice(ctx, telegramID, token)
}

func (h *HybridBotSessionStore) Close() error {
	close(h.done)
	var redisErr error
	if h.redis != nil {
		redisErr = h.redis.Close()
	}
	_ = h.fallback.Close()
	return redisErr
}

func (h *HybridBotSessionStore) healthCheck() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	consecutiveSuccesses := 0

	for {
		select {
		case <-h.done:
			return
		case <-ticker.C:
			if h.redis == nil {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			err := h.redis.client.Ping(ctx).Err()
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

func (h *HybridBotSessionStore) isDegraded() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.degraded
}

func (h *HybridBotSessionStore) markDegraded() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.degraded {
		h.degraded = true
		if h.logger != nil {
			h.logger.Warn("Bot session store degraded to in-memory mode")
		}
	}
}

func (h *HybridBotSessionStore) clearDegraded() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.degraded {
		h.degraded = false
		if h.logger != nil {
			h.logger.Info("Bot session store recovered to Redis mode")
		}
	}
}

func downloadChoiceKey(telegramID int64) string {
	return fmt.Sprintf("bot:session:download-choice:%d", telegramID)
}
