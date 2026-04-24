package main

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/api"
	apimiddleware "fetchmoona/internal/api/middleware"
	"fetchmoona/internal/auth"
	"fetchmoona/internal/config"
	"fetchmoona/internal/netutil"
)

type fixedWindowLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string]fixedWindowEntry
}

type fixedWindowEntry struct {
	count      int
	windowEnds time.Time
}

func newFixedWindowLimiter(limit int, window time.Duration) *fixedWindowLimiter {
	if limit <= 0 || window <= 0 {
		return nil
	}
	return &fixedWindowLimiter{limit: limit, window: window, entries: make(map[string]fixedWindowEntry)}
}

func (l *fixedWindowLimiter) Allow(key string, now time.Time) bool {
	if l == nil || strings.TrimSpace(key) == "" {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for existingKey, entry := range l.entries {
		if now.After(entry.windowEnds) {
			delete(l.entries, existingKey)
		}
	}
	entry, ok := l.entries[key]
	if !ok || now.After(entry.windowEnds) {
		l.entries[key] = fixedWindowEntry{count: 1, windowEnds: now.Add(l.window)}
		return true
	}
	if entry.count >= l.limit {
		return false
	}
	entry.count++
	l.entries[key] = entry
	return true
}

var clientIPFromRequest = netutil.ClientIP

const (
	webBootstrapHeader           = "X-Web-Key"
	cloudflareWorkerHeader       = "CF-Worker"
	minimumBootstrapSecretLength = 16
)

type authMode struct {
	EnableJWT    bool
	EnableAPIKey bool
}

func (m authMode) Enabled() bool {
	return m.EnableJWT || m.EnableAPIKey
}

func resolveAuthMode(cfg config.AuthConfig) (authMode, error) {
	mode := authMode{
		EnableJWT:    strings.TrimSpace(cfg.JWTSecret) != "",
		EnableAPIKey: strings.TrimSpace(cfg.APIKeysJSON) != "",
	}
	if !mode.EnableJWT && len(cfg.WebClientIDs) > 0 {
		return mode, fmt.Errorf("WEB_CLIENT_IDS requires JWT_SECRET")
	}
	if mode.EnableJWT && len(cfg.WebClientIDs) == 0 {
		return mode, fmt.Errorf("JWT_SECRET requires WEB_CLIENT_IDS")
	}
	if mode.EnableJWT && strings.TrimSpace(cfg.WebBootstrapSecret) == "" {
		return mode, fmt.Errorf("JWT_SECRET requires WEB_BOOTSTRAP_SECRET")
	}
	if mode.EnableJWT && len(strings.TrimSpace(cfg.WebBootstrapSecret)) < minimumBootstrapSecretLength {
		return mode, fmt.Errorf("WEB_BOOTSTRAP_SECRET must be at least %d characters", minimumBootstrapSecretLength)
	}
	if mode.EnableJWT && cfg.JWTExpiry <= 0 {
		return mode, fmt.Errorf("JWT_EXPIRY must be positive when JWT auth is enabled")
	}
	return mode, nil
}

func setupAuthRoutes(cfg config.Config, baseHandler http.Handler) (http.Handler, authMode, error) {
	mode, err := resolveAuthMode(cfg.Auth)
	if err != nil {
		return nil, mode, err
	}
	if !mode.Enabled() {
		return baseHandler, mode, nil
	}

	var jwtAuth *auth.JWTAuthenticator
	if mode.EnableJWT {
		jwtAuth = auth.NewJWTAuthenticator(
			[]byte(cfg.Auth.JWTSecret),
			cfg.Auth.JWTIssuer,
			cfg.Auth.WebClientIDs,
			cfg.Auth.JWTExpiry,
		)
	}

	var keyStore *auth.MemoryKeyStore
	if mode.EnableAPIKey {
		var apiKeys []auth.APIKey
		if err := json.Unmarshal([]byte(cfg.Auth.APIKeysJSON), &apiKeys); err != nil {
			return nil, mode, err
		}
		if len(apiKeys) == 0 {
			return nil, mode, fmt.Errorf("API_KEYS_JSON must contain at least one key when API key auth is enabled")
		}
		keyStore = auth.NewMemoryKeyStore(apiKeys)
	}

	root := http.NewServeMux()
	root.Handle("/", baseHandler)
	webSessionIPLimiter := newFixedWindowLimiter(cfg.Auth.WebSessionRateLimit, cfg.Auth.WebSessionRateWindow)
	webSessionClientLimiter := newFixedWindowLimiter(cfg.Auth.WebSessionRateLimit, cfg.Auth.WebSessionRateWindow)

	if mode.EnableAPIKey {
		root.Handle("/api/v1/", auth.APIKeyMiddleware(keyStore)(withRoutePrefix(baseHandler, "/api/v1", "/api/v1")))
	}
	if mode.EnableJWT {
		root.HandleFunc("POST /api/web/session", handleSessionBootstrap(jwtAuth, cfg.Auth.WebBootstrapSecret, webSessionIPLimiter, webSessionClientLimiter))
		root.Handle("/api/web/", auth.JWTMiddleware(jwtAuth)(withRoutePrefix(baseHandler, "/api/web", "/api/v1")))
	}

	return root, mode, nil
}

func withRoutePrefix(next http.Handler, publicPrefix, targetPrefix string) http.Handler {
	publicPrefix = normalizePrefix(publicPrefix)
	targetPrefix = normalizePrefix(targetPrefix)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clone := r.Clone(r.Context())
		clone.Header = r.Header.Clone()
		clone.Header.Set(api.RoutePrefixHeader, publicPrefix)
		if clone.URL != nil {
			copiedURL := *clone.URL
			clone.URL = &copiedURL
		}
		if publicPrefix != targetPrefix && strings.HasPrefix(clone.URL.Path, publicPrefix) {
			// Explicitly block /api/web/proxy to force usage of /api/v1/proxy
			if publicPrefix == "/api/web" && strings.HasSuffix(strings.TrimRight(clone.URL.Path, "/"), "/proxy") {
				http.Error(w, "Endpoint not available under this prefix. Use /api/v1/proxy instead.", http.StatusNotFound)
				return
			}
			clone.URL.Path = targetPrefix + strings.TrimPrefix(clone.URL.Path, publicPrefix)
		}
		next.ServeHTTP(w, clone)
	})
}

func normalizePrefix(prefix string) string {
	prefix = strings.TrimSpace(prefix)
	prefix = strings.TrimRight(prefix, "/")
	if prefix == "" {
		return "/"
	}
	if !strings.HasPrefix(prefix, "/") {
		return "/" + prefix
	}
	return prefix
}

func handleSessionBootstrap(jwtAuth *auth.JWTAuthenticator, bootstrapSecret string, ipLimiter, clientLimiter *fixedWindowLimiter) http.HandlerFunc {
	expectedSecret := strings.TrimSpace(bootstrapSecret)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeSessionError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if strings.TrimSpace(r.Header.Get(cloudflareWorkerHeader)) != "" {
			slog.Warn("session_bootstrap_blocked", "reason", "cloudflare_worker_header", "client_ip", clientIPFromRequest(r))
			writeSessionError(w, r, http.StatusForbidden, "blocked_cf_worker_request", "request source is blocked")
			return
		}

		clientIP := clientIPFromRequest(r)
		now := time.Now()
		if !ipLimiter.Allow("ip:"+clientIP, now) {
			slog.Warn("session_bootstrap_rate_limited", "scope", "ip", "client_ip", clientIP)
			writeSessionError(w, r, http.StatusTooManyRequests, "web_session_rate_limited", "too many session bootstrap requests")
			return
		}

		providedSecret := strings.TrimSpace(r.Header.Get(webBootstrapHeader))
		if !constantTimeEquals(providedSecret, expectedSecret) {
			slog.Warn("session_bootstrap_rejected", "reason", "invalid_web_key", "client_ip", clientIP)
			writeSessionError(w, r, http.StatusUnauthorized, "invalid_web_key", "invalid web bootstrap key")
			return
		}

		var body struct {
			ClientID string `json:"client_id"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&body); err != nil {
			writeSessionError(w, r, http.StatusBadRequest, "invalid_request_body", "invalid request body")
			return
		}
		body.ClientID = strings.TrimSpace(body.ClientID)
		if body.ClientID == "" {
			writeSessionError(w, r, http.StatusBadRequest, "client_id_required", "client_id is required")
			return
		}
		if !clientLimiter.Allow("client:"+clientIP+"|"+strings.ToLower(body.ClientID), now) {
			slog.Warn("session_bootstrap_rate_limited", "scope", "ip_client", "client_ip", clientIP, "client_id", body.ClientID)
			writeSessionError(w, r, http.StatusTooManyRequests, "web_session_rate_limited", "too many session bootstrap requests")
			return
		}

		token, expiresIn, err := jwtAuth.CreateToken(body.ClientID)
		if err != nil {
			slog.Warn("session_bootstrap_rejected", "reason", sessionErrorCode(err), "client_ip", clientIP, "client_id", body.ClientID)
			writeSessionError(w, r, http.StatusBadRequest, sessionErrorCode(err), err.Error())
			return
		}
		slog.Info("session_bootstrap_issued", "client_ip", clientIP, "client_id", body.ClientID, "expires_in_seconds", expiresIn)

		writeSessionSuccess(w, r, map[string]any{
			"token":      token,
			"expires_in": expiresIn,
		})
	}
}

func constantTimeEquals(provided, expected string) bool {
	providedBytes := []byte(strings.TrimSpace(provided))
	expectedBytes := []byte(strings.TrimSpace(expected))
	if len(providedBytes) == 0 || len(providedBytes) != len(expectedBytes) {
		return false
	}
	return subtle.ConstantTimeCompare(providedBytes, expectedBytes) == 1
}

func writeSessionSuccess(w http.ResponseWriter, r *http.Request, data any) {
	writeSessionJSON(w, http.StatusOK, map[string]any{
		"success":          true,
		"response_time_ms": responseTimeMS(r),
		"data":             data,
	})
}

func writeSessionError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	errorPayload := map[string]any{
		"code":    strings.TrimSpace(code),
		"message": strings.TrimSpace(message),
	}
	if requestID := apimiddleware.FromContext(r.Context()); requestID != "" {
		errorPayload["request_id"] = requestID
	}
	writeSessionJSON(w, status, map[string]any{
		"success":          false,
		"response_time_ms": responseTimeMS(r),
		"error":            errorPayload,
	})
}

func writeSessionJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func responseTimeMS(r *http.Request) int64 {
	if r == nil {
		return 0
	}
	startedAt := apimiddleware.StartedAtFromContext(r.Context())
	if startedAt.IsZero() {
		return 0
	}
	return time.Since(startedAt).Milliseconds()
}

func sessionErrorCode(err error) string {
	switch err {
	case auth.ErrInvalidClientID:
		return "invalid_client_id"
	default:
		return "session_creation_failed"
	}
}
