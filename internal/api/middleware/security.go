package middleware

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/requestctx"

	"github.com/redis/go-redis/v9"
)

const (
	ChannelAPI = requestctx.ChannelAPI
	ChannelWeb = requestctx.ChannelWeb
)

const (
	ActorAnonymous = requestctx.ActorAnonymous
	ActorUser      = requestctx.ActorUser
	ActorAPIKey    = requestctx.ActorAPIKey
)

type APIKeyValidator interface {
	ValidateAPIKey(ctx context.Context, rawKey string) (apiKeyID, ownerUserID string, err error)
}

type APIKeyRequirementChecker interface {
	APIKeyRequired(ctx context.Context) bool
}

type WebTrustConfig struct {
	SharedSecret string
	MaxAge       time.Duration
	NonceStore   WebNonceStore
}

type WebNonceStore interface {
	Reserve(nonce string, expiresAt time.Time) bool
}

type inMemoryNonceStore struct {
	nowFn         func() time.Time
	cleanupEvery  time.Duration
	lastCleanupAt time.Time
	mu            sync.Mutex
	items         map[string]time.Time
}

const maxNonceStoreSize = 10_000

type RouteSecurityOptions struct {
	APIKeyRequirement APIKeyRequirementChecker
	APIKeyValidator   APIKeyValidator
	ForceAPIKey       bool
	WebTrust          WebTrustConfig
}

type authErrorEnvelope struct {
	Success        bool  `json:"success"`
	ResponseTimeMS int64 `json:"response_time_ms"`
	Error          struct {
		Kind      string `json:"kind"`
		Code      string `json:"code"`
		Message   string `json:"message"`
		RequestID string `json:"request_id,omitempty"`
	} `json:"error"`
}

func WithChannel(ctx context.Context, channel string) context.Context {
	return requestctx.WithChannel(ctx, channel)
}

func ChannelFromContext(ctx context.Context) string {
	return requestctx.Channel(ctx)
}

func WithActor(ctx context.Context, actorType, userID, apiKeyID string) context.Context {
	return requestctx.WithActor(ctx, actorType, userID, apiKeyID)
}

func ActorTypeFromContext(ctx context.Context) string {
	return requestctx.ActorType(ctx)
}

func UserIDFromContext(ctx context.Context) string {
	return requestctx.UserID(ctx)
}

func APIKeyIDFromContext(ctx context.Context) string {
	return requestctx.APIKeyID(ctx)
}

func WithRouteAction(ctx context.Context, action string) context.Context {
	return requestctx.WithRouteAction(ctx, action)
}

func RouteActionFromContext(ctx context.Context) string {
	return requestctx.RouteAction(ctx)
}

func RouteSecurity(options RouteSecurityOptions) Middleware {
	apiKeyMiddleware := RequireAPIKey(options.APIKeyValidator)
	webTrustMiddleware := RequireWebTrust(options.WebTrust)

	return func(next http.Handler) http.Handler {
		apiProtected := apiKeyMiddleware(next)
		webProtected := webTrustMiddleware(next)

		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimSpace(r.URL.Path)
			if strings.HasPrefix(path, "/health") || strings.HasPrefix(path, "/healthz/") {
				next.ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(path, "/api/v1/web/") {
				webProtected.ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(path, "/api/v1/") {
				if options.ForceAPIKey || (options.APIKeyRequirement != nil && options.APIKeyRequirement.APIKeyRequired(r.Context())) {
					apiProtected.ServeHTTP(w, r)
					return
				}
				ctx := WithChannel(r.Context(), ChannelAPI)
				ctx = WithActor(ctx, ActorAnonymous, "", "")
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func RequireAPIKey(validator APIKeyValidator) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if validator == nil {
				writeAuthError(w, r, http.StatusServiceUnavailable, "auth_api_key_validator_unavailable", "api key validation is unavailable")
				return
			}

			rawKey := strings.TrimSpace(r.Header.Get("X-API-Key"))
			if rawKey == "" {
				writeAuthError(w, r, http.StatusUnauthorized, "auth_missing_api_key", "missing X-API-Key")
				return
			}

			apiKeyID, ownerUserID, err := validator.ValidateAPIKey(r.Context(), rawKey)
			if err != nil {
				writeAuthError(w, r, http.StatusUnauthorized, "auth_invalid_api_key", "invalid api key")
				return
			}

			ctx := WithChannel(r.Context(), ChannelAPI)
			ctx = WithActor(ctx, ActorAPIKey, ownerUserID, apiKeyID)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func RequireWebTrust(cfg WebTrustConfig) Middleware {
	nonceStore := cfg.NonceStore
	if nonceStore == nil {
		nonceStore = NewInMemoryNonceStore()
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.TrimSpace(cfg.SharedSecret) == "" {
				writeAuthError(w, r, http.StatusInternalServerError, "auth_web_trust_unconfigured", "web trust is not configured")
				return
			}

			timestamp := strings.TrimSpace(r.Header.Get("X-DA-Timestamp"))
			nonce := strings.TrimSpace(r.Header.Get("X-DA-Nonce"))
			signature := strings.TrimSpace(r.Header.Get("X-DA-Signature"))
			if timestamp == "" || nonce == "" || signature == "" {
				writeAuthError(w, r, http.StatusUnauthorized, "auth_missing_web_trust_headers", "missing web trust headers")
				return
			}

			ts, err := strconv.ParseInt(timestamp, 10, 64)
			if err != nil {
				writeAuthError(w, r, http.StatusUnauthorized, "auth_invalid_timestamp", "invalid timestamp")
				return
			}
			now := time.Now().Unix()
			delta := now - ts
			if delta < 0 {
				delta = -delta
			}
			if time.Duration(delta)*time.Second > cfg.MaxAge {
				writeAuthError(w, r, http.StatusUnauthorized, "auth_expired_signature", "expired signature")
				return
			}

			bodyBytes, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
			if err != nil {
				writeAuthError(w, r, http.StatusBadRequest, "auth_invalid_body", "failed to read request body")
				return
			}
			r.Body.Close()
			r.Body = io.NopCloser(bytes.NewReader(bodyBytes))

			message := fmt.Sprintf("%s\n%s\n%s\n%s\n%s", r.Method, requestTargetForSignature(r), timestamp, nonce, string(bodyBytes))
			mac := hmac.New(sha256.New, []byte(cfg.SharedSecret))
			mac.Write([]byte(message))
			expected := hex.EncodeToString(mac.Sum(nil))
			if !hmac.Equal([]byte(expected), []byte(signature)) {
				writeAuthError(w, r, http.StatusUnauthorized, "auth_invalid_signature", "invalid signature")
				return
			}

			nonceExpiry := time.Unix(ts, 0).Add(cfg.MaxAge)
			if !nonceStore.Reserve(nonce, nonceExpiry) {
				writeAuthError(w, r, http.StatusUnauthorized, "auth_replayed_nonce", "replayed nonce")
				return
			}

			userID := strings.TrimSpace(r.Header.Get("X-DA-User-Id"))
			actor := ActorAnonymous
			if userID != "" {
				actor = ActorUser
			}

			ctx := WithChannel(r.Context(), ChannelWeb)
			ctx = WithActor(ctx, actor, userID, "")
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func NewInMemoryNonceStore() WebNonceStore {
	return &inMemoryNonceStore{
		nowFn:        time.Now,
		cleanupEvery: time.Minute,
		items:        make(map[string]time.Time),
	}
}

func (s *inMemoryNonceStore) Reserve(nonce string, expiresAt time.Time) bool {
	nonce = strings.TrimSpace(nonce)
	if nonce == "" {
		return false
	}
	now := s.nowFn()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.lastCleanupAt.IsZero() || now.Sub(s.lastCleanupAt) >= s.cleanupEvery {
		s.sweepExpiredLocked(now)
		s.lastCleanupAt = now
	}

	if len(s.items) >= maxNonceStoreSize {
		s.sweepExpiredLocked(now)
		if len(s.items) >= maxNonceStoreSize {
			return false
		}
	}

	if expiry, exists := s.items[nonce]; exists && expiry.After(now) {
		return false
	}
	s.items[nonce] = expiresAt
	return true
}

func (s *inMemoryNonceStore) sweepExpiredLocked(now time.Time) {
	for nonce, expiry := range s.items {
		if !expiry.After(now) {
			delete(s.items, nonce)
		}
	}
}

func writeAuthError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	payload := authErrorEnvelope{Success: false}
	payload.Error.Kind = "auth"
	payload.Error.Code = code
	payload.Error.Message = message

	if r != nil {
		payload.Error.RequestID = FromContext(r.Context())
		startedAt := StartedAtFromContext(r.Context())
		if !startedAt.IsZero() {
			payload.ResponseTimeMS = time.Since(startedAt).Milliseconds()
		}
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoded, _ := json.Marshal(payload)
	_, _ = w.Write(append(encoded, '\n'))
}

func requestTargetForSignature(r *http.Request) string {
	if r == nil || r.URL == nil {
		return "/"
	}
	path := strings.TrimSpace(r.URL.EscapedPath())
	if path == "" {
		path = "/"
	}
	if strings.TrimSpace(r.URL.RawQuery) == "" {
		return path
	}
	return path + "?" + r.URL.RawQuery
}

// --- Hybrid Redis Nonce Store ---

type HybridNonceStore struct {
	redis    *redis.Client
	fallback *inMemoryNonceStore
	mu       sync.Mutex
	degraded bool
	logger   *slog.Logger
	done     chan struct{}
}

func NewHybridNonceStore(redisURL string, cleanupEvery time.Duration, logger *slog.Logger) WebNonceStore {
	h := &HybridNonceStore{
		fallback: NewInMemoryNonceStore().(*inMemoryNonceStore),
		logger:   logger,
		done:     make(chan struct{}),
	}
	if cleanupEvery > 0 {
		h.fallback.cleanupEvery = cleanupEvery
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
			logger.Warn("Failed to parse Redis URL for nonce store, using in-memory only", "error", err)
		}
	}

	return h
}

func (h *HybridNonceStore) Reserve(nonce string, expiresAt time.Time) bool {
	// Try Redis first if not degraded
	if h.redis != nil && !h.isDegraded() {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		ttl := time.Until(expiresAt)
		if ttl <= 0 {
			return false
		}
		ok, err := h.redis.SetNX(ctx, "nonce:"+nonce, "1", ttl).Result()
		if err == nil {
			return ok
		}

		h.markDegraded()
	}

	// Fallback to in-memory
	return h.fallback.Reserve(nonce, expiresAt)
}

func (h *HybridNonceStore) healthCheck() {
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

// Close stops the health check goroutine and closes the Redis client.
func (h *HybridNonceStore) Close() {
	close(h.done)
	if h.redis != nil {
		h.redis.Close()
	}
}

func (h *HybridNonceStore) isDegraded() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.degraded
}

func (h *HybridNonceStore) markDegraded() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.degraded {
		h.degraded = true
		if h.logger != nil {
			h.logger.Warn("Nonce store degraded to in-memory mode")
		}
	}
}

func (h *HybridNonceStore) clearDegraded() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.degraded {
		h.degraded = false
		if h.logger != nil {
			h.logger.Info("Nonce store recovered to Redis mode")
		}
	}
}
