package http

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fetchmoona/internal/accounts"
	"fetchmoona/internal/browser"
	"fetchmoona/internal/downloader"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type ctxKey string

const requestIDKey ctxKey = "request_id"
const costKey ctxKey = "cost"
const userIDKey ctxKey = "user_id"
const internalChannelKey ctxKey = "internal_channel"
const internalAccountIDKey ctxKey = "internal_account_id"
const internalOperatorRoleKey ctxKey = "internal_operator_role"
const internalOperatorActorKey ctxKey = "internal_operator_actor"
const internalClientIPKey ctxKey = "internal_client_ip"
const trustedWebContextKey ctxKey = "trusted_web_context"

func trustedWebContextFromRequest(ctx context.Context) (trustedWebContext, bool) {
	value, ok := ctx.Value(trustedWebContextKey).(trustedWebContext)
	return value, ok
}

// Middleware wraps an http.Handler with extra behaviour.
type Middleware func(http.Handler) http.Handler

// Chain applies middlewares in order (first listed runs outermost).
func Chain(h http.Handler, mws ...Middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// SecurityHeaders sets defensive HTTP response headers that help
// mitigate common web attacks. All values are static and safe for API servers.
func SecurityHeaders() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
			next.ServeHTTP(w, r)
		})
	}
}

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
			originMatched := false

			if len(origins) > 0 {
				// Production: strict origin check against allowed list.
				for _, o := range origins {
					if origin == o {
						w.Header().Set("Access-Control-Allow-Origin", origin)
						w.Header().Set("Vary", "Origin")
						originMatched = true
						break
					}
				}
			} else {
				// Dev mode: allow all (server is loopback-only anyway).
				w.Header().Set("Access-Control-Allow-Origin", "*")
				originMatched = true
			}

			if r.Method == http.MethodOptions {
				// Preflight: reject cross-origin requests from disallowed origins
				// with 403 so attackers can't probe endpoint existence via 204.
				if !originMatched && origin != "" {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Request-ID, X-User-API-Key")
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
			if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/v1/web/download/") {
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
	if method == http.MethodPost && path == "/v1/web/extract" {
		return 5.0
	}

	// Download initiation: very expensive (starts background goroutines, disk I/O)
	if method == http.MethodPost && path == "/v1/web/download" {
		return 10.0
	}

	// Download polling: cheap (just reads task status from memory)
	if method == http.MethodGet && strings.HasPrefix(path, "/v1/web/download/") && !strings.HasSuffix(path, "/file") {
		return 0.5
	}

	// Download file streaming: expensive (disk I/O, network bandwidth)
	if method == http.MethodGet && strings.HasSuffix(path, "/file") {
		return 8.0
	}

	// Merge/Convert: very expensive (ffmpeg subprocess, CPU intensive)
	if method == http.MethodPost && (path == "/v1/web/merge" || path == "/v1/web/convert") {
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

// clientIP extracts the client IP from the HMAC-trusted X-DA-Client-IP header
// first, then the X-Forwarded-For header (standard proxy chain), falling back
// to the TCP RemoteAddr for direct local/public requests.
// The X-DA-Client-IP is set by the Nuxt HMAC proxy and is HMAC-verified, so
// it cannot be forged by external callers.
func clientIP(r *http.Request) string {
	if ip := InternalClientIPFromContext(r.Context()); ip != "" {
		return ip
	}
	// Standard proxy chain: X-Forwarded-For is set by Railway, Cloudflare,
	// or any RFC 7239-compliant reverse proxy. Use the leftmost (original client) IP.
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
		if i := strings.IndexByte(fwd, ','); i >= 0 {
			return strings.TrimSpace(fwd[:i])
		}
		return strings.TrimSpace(fwd)
	}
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

// InternalClientIPFromContext returns the trusted client IP forwarded by the
// Nuxt HMAC proxy via X-DA-Client-IP. Empty means the call did not go through
// the trusted HMAC ingress (e.g. public API or direct local request).
func InternalClientIPFromContext(ctx context.Context) string {
	ip, _ := ctx.Value(internalClientIPKey).(string)
	return ip
}

// InternalOperatorActor is the current repository-authorized operator identity.
// It deliberately excludes credentials and other account data that downstream
// operator handlers do not need.
type InternalOperatorActor struct {
	UserID string
	Role   accounts.UserRole
}

// InternalOperatorActorFromContext returns the current operator established by
// InternalOperatorAuth. The signed ingress claims alone never populate it.
func InternalOperatorActorFromContext(ctx context.Context) (InternalOperatorActor, bool) {
	actor, ok := ctx.Value(internalOperatorActorKey).(InternalOperatorActor)
	return actor, ok
}

type operatorAuthorityStore interface {
	GetUser(context.Context, string) (accounts.User, error)
}

// InternalOperatorAuth gates internal operator routes against current account
// state. It requires HMAC-verified web claims, then reloads the signed account
// and requires an active moderator/admin whose current role exactly matches the
// signed role. Public API keys and stale elevated claims are never sufficient.
func InternalOperatorAuth(store operatorAuthorityStore, log *slog.Logger) Middleware {
	if log == nil {
		log = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if InternalChannelFromContext(r.Context()) != "web" {
				WriteError(w, http.StatusUnauthorized, "unauthorized", "unauthorized", 0)
				return
			}
			accountID := InternalAccountIDFromContext(r.Context())
			if accountID == "" {
				WriteError(w, http.StatusUnauthorized, "unauthorized", "unauthorized", 0)
				return
			}
			signedRole := accounts.UserRole(InternalOperatorRoleFromContext(r.Context()))
			if signedRole != accounts.UserRoleModerator && signedRole != accounts.UserRoleAdmin {
				WriteError(w, http.StatusForbidden, "forbidden", "operator authority required", 0)
				return
			}
			if store == nil {
				log.Warn("operator authority unavailable", slog.String("request_id", RequestIDFrom(r.Context())), slog.String("category", "store_unconfigured"))
				WriteError(w, http.StatusServiceUnavailable, "service_unavailable", "operator authority unavailable", 0)
				return
			}
			user, err := store.GetUser(r.Context(), accountID)
			if err != nil {
				if errors.Is(err, accounts.ErrUserNotFound) || errors.Is(err, accounts.ErrInvalidUserID) || errors.Is(err, accounts.ErrUserSuspended) || errors.Is(err, accounts.ErrUserBanned) {
					WriteError(w, http.StatusForbidden, "forbidden", "operator authority required", 0)
					return
				}
				log.Warn("operator authority unavailable", slog.String("request_id", RequestIDFrom(r.Context())), slog.String("category", "store_lookup"))
				WriteError(w, http.StatusServiceUnavailable, "service_unavailable", "operator authority unavailable", 0)
				return
			}
			if user.ID != accountID || user.Status != accounts.UserActive || (user.Role != accounts.UserRoleModerator && user.Role != accounts.UserRoleAdmin) || user.Role != signedRole {
				WriteError(w, http.StatusForbidden, "forbidden", "operator authority required", 0)
				return
			}
			actor := InternalOperatorActor{UserID: user.ID, Role: user.Role}
			ctx := context.WithValue(r.Context(), internalOperatorActorKey, actor)
			next.ServeHTTP(w, r.WithContext(ctx))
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

// withUserID returns a context with the user ID added.
func withUserID(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, userIDKey, userID)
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

// jsonBufPool reuses byte buffers for JSON serialization.
// Avoids per-response allocation from json.NewEncoder's internal buffer.
var jsonBufPool = sync.Pool{
	New: func() interface{} { return new(bytes.Buffer) },
}

// Response is the consistent JSON envelope returned by all endpoints.
type Response struct {
	OK             bool   `json:"ok"`
	Data           any    `json:"data,omitempty"`
	Error          string `json:"error,omitempty"`
	Message        string `json:"message,omitempty"`
	ResponseTimeMs int64  `json:"response_time_ms"`
}

// WriteJSON writes a Response with the given status code using a pooled buffer.
// Marshal → single Write is faster than Encoder.Encode because it avoids the
// extra syscall from streaming writes and enables buffer reuse.
func WriteJSON(w http.ResponseWriter, status int, resp Response) {
	buf := jsonBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer jsonBufPool.Put(buf)

	if err := json.NewEncoder(buf).Encode(resp); err != nil {
		slog.Warn("api: failed to encode response", "error", err)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

// WriteSuccess writes a 200 OK success response.
func WriteSuccess(w http.ResponseWriter, data any, elapsed int64) {
	WriteJSON(w, http.StatusOK, Response{
		OK:             true,
		Data:           data,
		ResponseTimeMs: elapsed,
	})
}

// WriteError writes an error response with the given status, code, and message.
func WriteError(w http.ResponseWriter, status int, errCode, message string, elapsed int64) {
	WriteErrorData(w, status, errCode, message, nil, elapsed)
}

func WriteErrorData(w http.ResponseWriter, status int, errCode, message string, data any, elapsed int64) {
	WriteJSON(w, status, Response{
		OK:             false,
		Data:           data,
		Error:          errCode,
		Message:        message,
		ResponseTimeMs: elapsed,
	})
}

// respondRawJSON writes pre-marshaled JSON bytes directly to avoid double serialization.
// This is used when data has already been marshaled (e.g., for caching) to avoid
// marshaling twice. The bytes should be the marshaled form of the data field.
func respondRawJSON(r *http.Request, w http.ResponseWriter, status int, data []byte) {
	buf := jsonBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	defer jsonBufPool.Put(buf)

	elapsed := elapsedFromCtx(r.Context())

	// Build JSON envelope manually to avoid re-marshaling data
	buf.WriteString(`{"ok":true,"data":`)
	buf.Write(data)
	buf.WriteString(`,"response_time_ms":`)
	buf.WriteString(strconv.FormatInt(elapsed, 10))
	buf.WriteByte('}')

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(buf.Len()))
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

// gzipPool reuses gzip writers across requests to avoid per-request allocation.
var gzipPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

// compressibilityCache caches Content-Type → compressible decisions.
// Avoids repeated string.ToLower/TrimSpace/IndexByte ops per request.
var compressibilityCache sync.Map

// minGzipSize is the minimum response body size before enabling gzip.
// Gzip has ~20 bytes of header overhead; compressing tiny responses wastes CPU.
const minGzipSize = 1024 // 1KB

// compressibleType reports whether a Content-Type should be gzip-compressed.
// Results are cached in compressibilityCache for O(1) lookup on repeated types.
func compressibleType(contentType string) bool {
	if contentType == "" {
		return false
	}

	// Check cache first (O(1) after first call for each Content-Type)
	if cached, ok := compressibilityCache.Load(contentType); ok {
		return cached.(bool)
	}

	// Slow path: parse and check
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}

	var result bool
	switch {
	case ct == "application/json",
		ct == "application/javascript",
		ct == "application/xml",
		ct == "image/svg+xml",
		strings.HasPrefix(ct, "text/"):
		result = true
	}

	compressibilityCache.Store(contentType, result)
	return result
}

// gzipResponseWriter buffers the decision to compress until the first write,
// once the Content-Type is known. If the type is not compressible it passes
// through untouched.
type gzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	wroteHeader bool
	compress    bool
}

func (w *gzipResponseWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true

	// Decide compression based on the final Content-Type. Skip when the body is
	// already encoded or a length/encoding was explicitly set by the handler.
	h := w.Header()
	if h.Get("Content-Encoding") == "" && compressibleType(h.Get("Content-Type")) {
		w.compress = true
		h.Del("Content-Length") // length changes after compression
		h.Set("Content-Encoding", "gzip")
		h.Add("Vary", "Accept-Encoding")
		w.gz = gzipPool.Get().(*gzip.Writer)
		w.gz.Reset(w.ResponseWriter)
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *gzipResponseWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.compress {
		return w.gz.Write(b)
	}
	return w.ResponseWriter.Write(b)
}

func (w *gzipResponseWriter) Flush() {
	if w.compress && w.gz != nil {
		w.gz.Flush()
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// close flushes and returns the pooled gzip writer.
func (w *gzipResponseWriter) close() {
	if w.compress && w.gz != nil {
		w.gz.Close()
		gzipPool.Put(w.gz)
		w.gz = nil
	}
}

// Compress gzips responses whose Content-Type is compressible, when the client
// advertises gzip support. Binary/media responses pass through unchanged.
func Compress() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				next.ServeHTTP(w, r)
				return
			}
			gw := &gzipResponseWriter{ResponseWriter: w}
			defer gw.close()
			next.ServeHTTP(gw, r)
		})
	}
}

// contextKey is an unexported type for context keys in this package.
type contextKey int

const timingKey contextKey = iota

// timingData holds request timing information with cached elapsed time.
// Using a pointer type reduces allocation overhead and enables caching.
type timingData struct {
	start   time.Time
	elapsed int64 // cached milliseconds, -1 if not computed
}

// withStartTime stores the request start time in the context.
// Returns a context with a timingData pointer for efficient access.
func withStartTime(ctx context.Context) context.Context {
	return context.WithValue(ctx, timingKey, &timingData{
		start:   time.Now(),
		elapsed: -1,
	})
}

// elapsedFromCtx returns milliseconds since the start time stored in context.
// Caches the result to avoid repeated time.Since() calls.
// Falls back to 0 if no start time is present.
func elapsedFromCtx(ctx context.Context) int64 {
	if td, ok := ctx.Value(timingKey).(*timingData); ok {
		// Return cached value if available (avoids repeated time.Since calls)
		if td.elapsed >= 0 {
			return td.elapsed
		}
		// Compute and cache elapsed time
		td.elapsed = time.Since(td.start).Milliseconds()
		return td.elapsed
	}
	return 0
}

// startTimeFromCtx returns the start time stored in context (for logging duration).
func startTimeFromCtx(ctx context.Context) time.Time {
	if td, ok := ctx.Value(timingKey).(*timingData); ok {
		return td.start
	}
	return time.Now()
}

// TimedHandler wraps an http.HandlerFunc to inject start time into the request context.
// Handlers wrapped with this can use respondOK/respondErr without manual time tracking.
func TimedHandler(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(withStartTime(r.Context()))
		fn(w, r)
	}
}

// respondOK writes a 200 success response with elapsed time from context.
func respondOK(r *http.Request, w http.ResponseWriter, data any) {
	WriteSuccess(w, data, elapsedFromCtx(r.Context()))
}

// respondErr writes an error response with elapsed time from context.
func respondErr(r *http.Request, w http.ResponseWriter, status int, code, message string) {
	WriteError(w, status, code, message, elapsedFromCtx(r.Context()))
}

// Config contains only HTTP transport policy; dependency construction remains with server.
type Config struct {
	AllowedOrigin        string
	HMACKeyring          map[string][]byte
	HMACActiveKID        string
	HMACMaxAge           time.Duration
	TelemetryPepper      string
	RateLimitRPM         int
	BodySizeLimitMB      int
	TelegramMaxBodyBytes int64
}
type Server struct {
	cfg       Config
	log       *slog.Logger
	service   *downloader.Service
	store     accounts.Repository
	pool      *browser.Pool
	version   string
	telegram  http.Handler
	readiness *ReadinessDeps
	stats     *accounts.StatFlusher
}

func New(cfg Config, log *slog.Logger, service *downloader.Service, store accounts.Repository, pool *browser.Pool, version string, telegram http.Handler, readiness *ReadinessDeps) (*Server, error) {
	if log == nil {
		log = slog.Default()
	}
	if service == nil {
		return nil, fmt.Errorf("http transport: downloader service is required")
	}
	if store == nil {
		return nil, fmt.Errorf("http transport: account store is required")
	}
	if pool == nil {
		return nil, fmt.Errorf("http transport: browser cookie pool is required")
	}
	return &Server{cfg: cfg, log: log, service: service, store: store, pool: pool, version: version, telegram: telegram, readiness: readiness}, nil
}

// SetStatFlusher attaches the async stats flusher to the HTTP transport.
func (s *Server) SetStatFlusher(f *accounts.StatFlusher) {
	s.stats = f
}
func (s *Server) Handler(ctx context.Context) http.Handler {
	media := &mediaHandler{service: s.service}
	auth := newAuthSystem(ctx, s.cfg.HMACKeyring, s.cfg.HMACActiveKID, s.cfg.HMACMaxAge, s.log)
	webAuth := newWebAuthHandler(s.store, s.log)
	account := newWebAccountHandler(s.store, s.log)
	keys := newAccountKeysHandler(s.store, s.log)
	billing := newAccountBilling(s.store, s.log, s.cfg.TelemetryPepper)
	users := newOperatorUsersHandler(s.store, s.log)
	operatorAuth := InternalOperatorAuth(s.store, s.log)
	cookies := newCookieHandler(s.pool, s.log)
	health := newHealthService(s.version, nil, s.readiness, s.log)
	nuxt := http.NewServeMux()
	nuxt.Handle("POST /v1/web/extract", TimedHandler(media.extract))
	nuxt.Handle("POST /v1/web/download", TimedHandler(media.download))
	nuxt.Handle("GET /v1/web/download/{id}", TimedHandler(media.status))
	nuxt.Handle("DELETE /v1/web/download/{id}", TimedHandler(media.cancel))
	nuxt.Handle("GET /v1/web/download/{id}/file", TimedHandler(media.file))
	nuxt.Handle("GET /v1/web/download/{id}/events", TimedHandler(media.subscribe))
	nuxt.Handle("POST /v1/web/merge", TimedHandler(media.merge))
	nuxt.Handle("POST /v1/web/convert", TimedHandler(media.convert))
	nuxt.Handle("GET /v1/web/auth/config", TrustedWebAuth()(TimedHandler(webAuth.config)))
	nuxt.Handle("POST /v1/web/auth/register", TrustedWebAuth()(TimedHandler(webAuth.register)))
	nuxt.Handle("POST /v1/web/auth/login", TrustedWebAuth()(TimedHandler(webAuth.login)))
	nuxt.Handle("POST /v1/web/auth/oauth", TrustedWebAuth()(TimedHandler(webAuth.oauth)))
	nuxt.Handle("POST /v1/web/auth/google/reauth", TrustedWebAccount()(TimedHandler(webAuth.googleReauth)))
	nuxt.Handle("GET /v1/web/auth/me", TrustedWebAccount()(TimedHandler(webAuth.me)))
	nuxt.Handle("PATCH /v1/web/auth/profile", TrustedWebAccount()(TimedHandler(webAuth.profile)))
	nuxt.Handle("PUT /v1/web/auth/password", TrustedWebAccount()(TimedHandler(webAuth.password)))
	nuxt.Handle("POST /v1/web/auth/verify-password", TrustedWebAccount()(TimedHandler(webAuth.verifyPassword)))
	nuxt.Handle("GET /v1/web/auth/profile", TrustedWebAccount()(TimedHandler(webAuth.profileGet)))
	// Usage is readable by both logged-in accounts and guest web identities.
	nuxt.Handle("GET /v1/web/account/usage", TrustedWebAuth()(TimedHandler(account.usage)))
	nuxt.Handle("GET /v1/web/account/activity", TrustedWebAccount()(TimedHandler(account.activity)))
	nuxt.Handle("GET /v1/web/account/telegram", TrustedWebAccount()(TimedHandler(account.telegramStatus)))
	nuxt.Handle("POST /v1/web/account/telegram/link-code", TrustedWebAccount()(TimedHandler(account.issueTelegramLinkCode)))
	nuxt.Handle("DELETE /v1/web/account/telegram/link", TrustedWebAccount()(TimedHandler(account.unlinkTelegram)))
	nuxt.Handle("GET /v1/web/account/keys", TrustedWebAccount()(TimedHandler(keys.list)))
	nuxt.Handle("POST /v1/web/account/keys", TrustedWebAccount()(TimedHandler(keys.create)))
	nuxt.Handle("POST /v1/web/account/keys/{id}/rotate", TrustedWebAccount()(TimedHandler(keys.rotate)))
	nuxt.Handle("DELETE /v1/web/account/keys/{id}", TrustedWebAccount()(TimedHandler(keys.revoke)))
	nuxt.Handle("GET /v1/internal/operator/users", operatorAuth(TimedHandler(users.list)))
	nuxt.Handle("GET /v1/internal/operator/users/{id}", operatorAuth(TimedHandler(users.detail)))
	nuxt.Handle("GET /v1/internal/operator/users/{id}/activity", operatorAuth(TimedHandler(users.activity)))
	nuxt.Handle("PATCH /v1/internal/operator/users/{id}/plan", operatorAuth(TimedHandler(users.setPlan)))
	nuxt.Handle("PATCH /v1/internal/operator/users/{id}/status", operatorAuth(TimedHandler(users.setStatus)))
	if accountStore, ok := s.store.(*accounts.Store); ok {
		stats := &siteStatsHandler{store: accountStore}
		nuxt.Handle("GET /v1/internal/stats", TimedHandler(stats.handleStats))
	}
	if runtimeStore, ok := s.store.(accounts.RuntimeTaskStore); ok {
		rt := newOperatorRuntimeHandler(runtimeStore, s.log)
		nuxt.Handle("GET /v1/internal/operator/runtime/tasks", operatorAuth(TimedHandler(rt.listTasks)))
		nuxt.Handle("GET /v1/internal/operator/runtime/events", operatorAuth(TimedHandler(rt.listEvents)))
		nuxt.Handle("GET /v1/internal/operator/runtime/metrics", operatorAuth(TimedHandler(rt.metrics)))
		nuxt.Handle("GET /v1/internal/operator/runtime/health", operatorAuth(TimedHandler(rt.health)))
	}
	nuxtHandler := Chain(nuxt, SecurityHeadersHardened(), Recover(s.log), RequestIDAssign(), Logger(s.log), Compress(), BodyLimit(s.cfg.BodySizeLimitMB), auth.InternalHMACAuth())
	if s.stats != nil {
		nuxtHandler = Chain(nuxtHandler, StatsMiddleware(s.stats, "web"))
	}
	root := http.NewServeMux()
	root.HandleFunc("GET /health", health.legacyHealthHandler)
	root.HandleFunc("GET /health/live", health.liveHandler)
	root.HandleFunc("GET /health/ready", health.readyHandler)
	root.HandleFunc("GET /v1/openapi.json", openAPIHandler)
	root.Handle("POST /v1/extract", billing.PublicIdentity()(TimedHandler(media.extract)))
	root.Handle("POST /v1/download", billing.PublicIdentity()(TimedHandler(media.download)))
	root.Handle("GET /v1/download/{id}", billing.PublicIdentity()(TimedHandler(media.status)))
	root.Handle("DELETE /v1/download/{id}", billing.PublicIdentity()(TimedHandler(media.cancel)))
	root.Handle("GET /v1/download/{id}/file", billing.PublicIdentity()(TimedHandler(media.file)))
	root.Handle("POST /v1/merge", billing.PublicIdentity()(TimedHandler(media.merge)))
	root.Handle("POST /v1/convert", billing.PublicIdentity()(TimedHandler(media.convert)))
	root.HandleFunc("POST /v1/cookies", internalOnly(TimedHandler(cookies.add)))
	root.HandleFunc("GET /v1/cookies", internalOnly(TimedHandler(cookies.list)))
	root.HandleFunc("DELETE /v1/cookies/{id}", internalOnly(TimedHandler(cookies.remove)))
	registerPprof(root, s.log)
	rootHandler := Chain(root, SecurityHeadersHardened(), Recover(s.log), RequestIDAssign(), Logger(s.log), Compress(), CORSHardened(s.cfg.AllowedOrigin), RateLimit(ctx, s.cfg.RateLimitRPM), BodyLimit(s.cfg.BodySizeLimitMB))
	if s.stats != nil {
		rootHandler = Chain(rootHandler, StatsMiddleware(s.stats, "api"))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/webhook/telegram" && r.Method == http.MethodPost:
			if s.telegram == nil {
				http.Error(w, "Telegram webhook not configured", http.StatusServiceUnavailable)
			} else {
				handler := Chain(s.telegram, SecurityHeadersHardened(), Recover(s.log), RequestIDAssign(), Logger(s.log), BodyLimitBytes(s.cfg.TelegramMaxBodyBytes))
				if s.stats != nil {
					handler = Chain(handler, StatsMiddleware(s.stats, "telegram"))
				}
				handler.ServeHTTP(w, r)
			}
		case strings.HasPrefix(r.URL.Path, "/v1/web/") || strings.HasPrefix(r.URL.Path, "/v1/internal/operator/"):
			nuxtHandler.ServeHTTP(w, r)
		default:
			rootHandler.ServeHTTP(w, r)
		}
	})
}
