package telegram

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
	ErrCallbackExpired = errors.New("telegram: callback expired")
	ErrCallbackOwner   = errors.New("telegram: callback owner mismatch")
	ErrCallbackReplay  = errors.New("telegram: callback already consumed")
)

// CallbackAction is opaque, owner-bound server-side state. The Telegram
// callback_data contains only its random token, never this action's fields.
type CallbackAction struct {
	Fallback *FallbackAction
	Quality  *QualityAction
}

// FallbackAction carries only a core-owned delivery reference, never a CDN URL.
type FallbackAction struct {
	AssetID   string
	Reference string
}

// QualityAction retains the original submitted post URL only inside the
// callback store so a one-time selection can begin a trusted in-process
// download. It is never encoded into Telegram callback data or a bot message.
type QualityAction struct {
	URL     string
	Quality string
}

// CallbackStore must atomically consume a token for its owner. Production
// implementations must use a shared atomic store such as Redis.
type CallbackStore interface {
	Issue(ctx context.Context, ownerTelegramUserID int64, action CallbackAction) (string, error)
	Consume(ctx context.Context, ownerTelegramUserID int64, token string) (CallbackAction, error)
}

type callbackEntry struct {
	ownerID   int64
	action    CallbackAction
	expiresAt time.Time
}

// memoryCallbackStore is deliberately unexported and development-only. A
// process-local store cannot defend one-time callbacks across replicas or restarts.
type memoryCallbackStore struct {
	mu      sync.Mutex
	entries map[string]callbackEntry
	ttl     time.Duration
	now     func() time.Time
}

// NewDevelopmentCallbackStore creates the only in-memory implementation and
// refuses any environment except explicitly configured development.
func NewDevelopmentCallbackStore(environment string, ttl time.Duration) (CallbackStore, error) {
	if environment != EnvironmentDevelopment {
		return nil, fmt.Errorf("telegram: in-memory callback store is development-only")
	}
	if ttl <= 0 || ttl > 24*time.Hour {
		return nil, fmt.Errorf("telegram: callback TTL must be between 1ns and 24h")
	}
	return &memoryCallbackStore{
		entries: make(map[string]callbackEntry),
		ttl:     ttl,
		now:     time.Now,
	}, nil
}

func (s *memoryCallbackStore) Issue(_ context.Context, ownerTelegramUserID int64, action CallbackAction) (string, error) {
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
	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeExpiredLocked(now)
	s.entries[token] = callbackEntry{
		ownerID:   ownerTelegramUserID,
		action:    action,
		expiresAt: now.Add(s.ttl),
	}
	return token, nil
}

func (s *memoryCallbackStore) Consume(_ context.Context, ownerTelegramUserID int64, token string) (CallbackAction, error) {
	if ownerTelegramUserID <= 0 || token == "" {
		return CallbackAction{}, ErrCallbackOwner
	}
	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[token]
	if !ok {
		return CallbackAction{}, ErrCallbackReplay
	}
	if !now.Before(entry.expiresAt) {
		delete(s.entries, token)
		return CallbackAction{}, ErrCallbackExpired
	}
	if entry.ownerID != ownerTelegramUserID {
		return CallbackAction{}, ErrCallbackOwner
	}
	delete(s.entries, token)
	return entry.action, nil
}

func (s *memoryCallbackStore) setNowForTest(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
}

func (s *memoryCallbackStore) purgeExpiredLocked(now time.Time) {
	for token, entry := range s.entries {
		if !now.Before(entry.expiresAt) {
			delete(s.entries, token)
		}
	}
}

func newCallbackToken() (string, error) {
	var bytes [24]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", fmt.Errorf("telegram: generate callback token: %w", err)
	}
	return "fm1_" + base64.RawURLEncoding.EncodeToString(bytes[:]), nil
}

func validateCallbackAction(action CallbackAction) error {
	if (action.Fallback == nil) == (action.Quality == nil) {
		return fmt.Errorf("telegram: callback action must contain exactly one action")
	}
	if action.Fallback != nil {
		if action.Fallback.AssetID == "" || action.Fallback.Reference == "" {
			return fmt.Errorf("telegram: fallback callback action is incomplete")
		}
		if strings.Contains(action.Fallback.Reference, "://") {
			return fmt.Errorf("telegram: fallback callback reference must be opaque")
		}
		return nil
	}
	if strings.TrimSpace(action.Quality.URL) == "" || strings.TrimSpace(action.Quality.Quality) == "" {
		return fmt.Errorf("telegram: quality callback action is incomplete")
	}
	return nil
}
