package api

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type ctxKey string

const requestIDKey ctxKey = "request_id"
const costKey ctxKey = "cost"
const userIDKey ctxKey = "user_id"
const apiKeyIDKey ctxKey = "api_key_id"
const internalChannelKey ctxKey = "internal_channel"
const internalAccountIDKey ctxKey = "internal_account_id"
const internalOperatorRoleKey ctxKey = "internal_operator_role"

// Middleware wraps an http.Handler with extra behaviour.
type Middleware func(http.Handler) http.Handler

// Chain applies middlewares in order (first listed runs outermost).
func Chain(h http.Handler, mws ...Middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// CORS restricts cross-origin access to the configured allowed origin.
// If no origin is configured, defaults to loopback-only access pattern.
// In development (no ALLOWED_ORIGIN set), allows all origins for convenience.
// CORS restricts cross-origin access to the configured allowed origin(s).
// ALLOWED_ORIGIN may be a single origin or a comma-separated list (whitespace trimmed).
// If no origin is configured, defaults to loopback-only access pattern.
// In development (no ALLOWED_ORIGIN set), allows all origins for convenience.
func CORS(allowedOrigin string) Middleware {
	var origins []string
	for _, o := range strings.Split(allowedOrigin, ",") {
		o = strings.TrimSpace(o)
		if o != "" {
			origins = append(origins, o)
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")

			if len(origins) > 0 {
				// Production: strict origin check against allowed list.
				for _, o := range origins {
					if origin == o {
						w.Header().Set("Access-Control-Allow-Origin", origin)
						w.Header().Set("Vary", "Origin")
						break
					}
				}
				// If origin doesn't match, no CORS headers = browser blocks it.
			} else {
				// Dev mode: allow all (server is loopback-only anyway).
				w.Header().Set("Access-Control-Allow-Origin", "*")
			}

			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Request-ID, X-User-API-Key")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// sanitizeRequestID validates a request ID — only allows alphanumeric, dashes,
// underscores, and dots, max 64 chars. Returns a new UUID if invalid.
func sanitizeRequestID(id string) string {
	if len(id) > 64 {
		return uuid.NewString()
	}
	for _, r := range id {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.') {
			return uuid.NewString()
		}
	}
	return id
}

// RequestID assigns a unique ID to each request and echoes it in a header.
func RequestID() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.Header.Get("X-Request-ID")
			if id == "" {
				id = uuid.NewString()
			} else {
				id = sanitizeRequestID(id)
			}
			w.Header().Set("X-Request-ID", id)
			ctx := context.WithValue(r.Context(), requestIDKey, id)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequestIDFrom extracts the request ID from a context.
func RequestIDFrom(ctx context.Context) string {
	if id, ok := ctx.Value(requestIDKey).(string); ok {
		return id
	}
	return ""
}

// BodyLimit caps the request body size in megabytes.
func BodyLimit(maxMB int) Middleware {
	maxBytes := int64(maxMB) * 1024 * 1024
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			next.ServeHTTP(w, r)
		})
	}
}

// BodyLimitBytes enforces an exact byte limit (no MB conversion).
// Used for Telegram webhook which requires precise byte-level enforcement.
func BodyLimitBytes(maxBytes int64) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			next.ServeHTTP(w, r)
		})
	}
}

// statusRecorder captures the status code written to the response.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Logger logs method, path, status, duration, and request ID per request.
// Download status polls are silenced entirely to avoid log noise.
func Logger(log *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r)

			// Skip noisy poll endpoints entirely (progress script polls every 300ms).
			if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/v1/download/") {
				return
			}

			log.Info("http request",
				slog.String("method", r.Method),
				slog.String("path", r.URL.Path),
				slog.Int("status", rec.status),
				slog.Duration("duration", time.Since(start)),
				slog.String("request_id", RequestIDFrom(r.Context())),
			)
		})
	}
}

// Recover converts panics into 500 responses and logs them.
func Recover(log *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					log.Error("panic recovered",
						slog.Any("panic", rec),
						slog.String("path", r.URL.Path),
					)
					WriteError(w, http.StatusInternalServerError, "internal_error", "internal server error", 0)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// tokenBucket represents a rate limit bucket for a single IP.
type tokenBucket struct {
	tokens     float64   // current token count
	lastRefill time.Time // last time tokens were added
}

// rateLimiter implements a per-IP token bucket rate limiter.
// O(1) per request instead of O(n) sliding window.
type rateLimiter struct {
	mu              sync.Mutex
	buckets         map[string]*tokenBucket
	rate            float64 // tokens per second
	burst           int     // max tokens (bucket size)
	maxIPs          int
	overflowWarning sync.Once
}

// RateLimit enforces a per-IP request budget per minute using token bucket algorithm with cost differentiation.
// Expensive routes (extract, download, merge, convert) consume more tokens than lightweight routes (polling, health).
// Accepts a context to allow stopping the background cleanup goroutine.
func RateLimit(ctx context.Context, rpm int) Middleware {
	rl := &rateLimiter{
		buckets: make(map[string]*tokenBucket),
		rate:    float64(rpm) / 60.0, // convert RPM to tokens per second
		burst:   rpm,                 // allow burst up to full minute's worth
		maxIPs:  100000,
	}

	// Periodic cleanup of stale buckets, stops when context is cancelled.
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				rl.cleanup()
			case <-ctx.Done():
				return
			}
		}
	}()

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if rl.burst <= 0 {
				next.ServeHTTP(w, r)
				return
			}
			ip := clientIP(r)
			cost := routeCost(r.Method, r.URL.Path)
			if !rl.allowWithCost(ip, cost) {
				WriteError(w, http.StatusTooManyRequests, "rate_limited", "too many requests", 0)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// routeCost returns the token cost for a given route based on computational expense.
// Heavy routes (extract, download, merge, convert) cost more to prevent abuse.
// Lightweight routes (polling, health) cost less to allow high-frequency status checks.
func routeCost(method, path string) float64 {
	// Extract routes: expensive (calls external APIs, parses HTML)
	if method == http.MethodPost && path == "/v1/extract" {
		return 5.0
	}

	// Download initiation: very expensive (starts background goroutines, disk I/O)
	if method == http.MethodPost && path == "/v1/download" {
		return 10.0
	}

	// Download polling: cheap (just reads task status from memory)
	if method == http.MethodGet && strings.HasPrefix(path, "/v1/download/") && !strings.HasSuffix(path, "/file") {
		return 0.5
	}

	// Download file streaming: expensive (disk I/O, network bandwidth)
	if method == http.MethodGet && strings.HasSuffix(path, "/file") {
		return 8.0
	}

	// Merge/Convert: very expensive (ffmpeg subprocess, CPU intensive)
	if method == http.MethodPost && (path == "/v1/merge" || path == "/v1/convert") {
		return 15.0
	}

	// Health check and other GET: free/cheap
	if method == http.MethodGet && path == "/health" {
		return 0.0
	}

	// Default cost for all other routes
	return 1.0
}

// allow reports whether an IP may make another request.
// O(1) complexity: calculate tokens to add, check if >= 1, consume.
func (rl *rateLimiter) allow(ip string) bool {
	return rl.allowWithCost(ip, 1.0)
}

// allowWithCost reports whether an IP may make another request with a specific token cost.
// O(1) complexity: calculate tokens to add, check if >= cost, consume.
func (rl *rateLimiter) allowWithCost(ip string, cost float64) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	// Fail-closed if too many unique IPs tracked (prevent OOM under DDoS).
	if len(rl.buckets) > rl.maxIPs {
		rl.overflowWarning.Do(func() {
			slog.Warn("rate limiter: IP table overflow, denying new IPs",
				slog.Int("tracked_ips", len(rl.buckets)),
				slog.Int("max_ips", rl.maxIPs),
			)
		})
		return false
	}

	now := time.Now()
	bucket, exists := rl.buckets[ip]
	if !exists {
		// New IP: start with full bucket
		bucket = &tokenBucket{
			tokens:     float64(rl.burst),
			lastRefill: now,
		}
		rl.buckets[ip] = bucket
	}

	// Refill tokens based on elapsed time
	elapsed := now.Sub(bucket.lastRefill).Seconds()
	bucket.tokens += elapsed * rl.rate
	if bucket.tokens > float64(rl.burst) {
		bucket.tokens = float64(rl.burst)
	}
	bucket.lastRefill = now

	// Check if we have enough tokens for this cost
	if bucket.tokens < cost {
		return false
	}

	// Consume tokens based on cost
	bucket.tokens -= cost
	return true
}

// cleanup drops buckets with no recent activity (stale for > 2x window).
func (rl *rateLimiter) cleanup() {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	// Remove buckets that haven't been used in 2 minutes (2x the 1-minute window)
	cutoff := time.Now().Add(-2 * time.Minute)
	for ip, bucket := range rl.buckets {
		if bucket.lastRefill.Before(cutoff) {
			delete(rl.buckets, ip)
		}
	}
}

// clientIP extracts the client IP from RemoteAddr directly.
// This server binds to 127.0.0.1 only — X-Forwarded-For and X-Real-IP are
// NOT trusted since there is no reverse proxy in front of this service.
func clientIP(r *http.Request) string {
	if r.RemoteAddr == "" {
		return "127.0.0.1:0"
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// internalOnly restricts access to internal endpoints.
// If INTERNAL_API_KEY is set, requires Authorization: Bearer <key>.
// Otherwise, only allows requests from loopback IPs (127.0.0.1, ::1).
func internalOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Check API key if configured.
		if key := os.Getenv("INTERNAL_API_KEY"); key != "" {
			auth := r.Header.Get("Authorization")
			expected := "Bearer " + key
			// Constant-time comparison to avoid timing side-channels (this
			// endpoint is reachable from any source when INTERNAL_API_KEY is set).
			if subtle.ConstantTimeCompare([]byte(auth), []byte(expected)) != 1 {
				WriteError(w, http.StatusUnauthorized, "unauthorized", "invalid or missing API key", 0)
				return
			}
			next(w, r)
			return
		}
		// No key configured — only allow loopback (RemoteAddr host is a numeric IP).
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		if host != "127.0.0.1" && host != "::1" {
			WriteError(w, http.StatusForbidden, "forbidden", "internal endpoints require loopback access", 0)
			return
		}
		next(w, r)
	}
}

// InternalChannelFromContext returns Nuxt's HMAC-verified ingress channel.
func InternalChannelFromContext(ctx context.Context) string {
	channel, _ := ctx.Value(internalChannelKey).(string)
	return channel
}

// InternalAccountIDFromContext returns Nuxt's HMAC-verified canonical account UUID.
// It is empty for unauthenticated web guests and all V1 console requests.
func InternalAccountIDFromContext(ctx context.Context) string {
	accountID, _ := ctx.Value(internalAccountIDKey).(string)
	return accountID
}

// InternalOperatorRoleFromContext returns the HMAC-verified operator role
// ("moderator" or "admin") set by Nuxt Nitro RBAC. It is empty when the
// caller is not an operator.
func InternalOperatorRoleFromContext(ctx context.Context) string {
	role, _ := ctx.Value(internalOperatorRoleKey).(string)
	return role
}

// InternalOperatorAuth is a middleware that gates internal operator routes.
// It requires that the request has passed InternalHMACAuth AND carries a
// verified operator role from the HMAC-signed context. A public API key or
// browser-provided role header is never sufficient.
func InternalOperatorAuth() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if InternalChannelFromContext(r.Context()) != "web" {
				WriteError(w, http.StatusUnauthorized, "unauthorized", "unauthorized", 0)
				return
			}
			role := InternalOperatorRoleFromContext(r.Context())
			if role != "moderator" && role != "admin" {
				WriteError(w, http.StatusForbidden, "forbidden", "operator role required", 0)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// UserIDFromContext extracts the user ID from a request context.
func UserIDFromContext(ctx context.Context) string {
	if id, ok := ctx.Value(userIDKey).(string); ok {
		return id
	}
	return ""
}

// KeyIDFromContext extracts the API key ID from a request context.
func KeyIDFromContext(ctx context.Context) string {
	if id, ok := ctx.Value(apiKeyIDKey).(string); ok {
		return id
	}
	return ""
}

// withUserID returns a context with the user ID added.
func withUserID(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, userIDKey, userID)
}

// withKeyID returns a context with the API key ID added.
func withKeyID(ctx context.Context, keyID string) context.Context {
	return context.WithValue(ctx, apiKeyIDKey, keyID)
}

// withCost returns a context with the cost value added.
func withCost(ctx context.Context, cost int) context.Context {
	return context.WithValue(ctx, costKey, cost)
}

// costFromContext extracts the cost from the request context.
func costFromContext(ctx context.Context) int {
	if cost, ok := ctx.Value(costKey).(int); ok {
		return cost
	}
	return 0
}

// TrustedWebAccount gates web handlers that require a specific HMAC-verified
// user account. It rejects requests with no signed X-DA-Account-ID.
func TrustedWebAccount() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if InternalChannelFromContext(r.Context()) != "web" {
				WriteError(w, http.StatusUnauthorized, "unauthorized", "unauthorized", 0)
				return
			}
			if InternalAccountIDFromContext(r.Context()) == "" {
				WriteError(w, http.StatusUnauthorized, "unauthorized", "account ID required", 0)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// TrustedWebAuth gates web handlers that require the HMAC-verified web
// channel but allow both authenticated users (with account ID) and guests
// (without account ID). Routes that need a user must also check
// InternalAccountIDFromContext.
func TrustedWebAuth() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if InternalChannelFromContext(r.Context()) != "web" {
				WriteError(w, http.StatusUnauthorized, "unauthorized", "unauthorized", 0)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
