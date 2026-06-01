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
func CORS(allowedOrigin string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")

			if allowedOrigin != "" {
				// Production: strict origin check.
				if origin == allowedOrigin {
					w.Header().Set("Access-Control-Allow-Origin", allowedOrigin)
					w.Header().Set("Vary", "Origin")
				}
				// If origin doesn't match, no CORS headers = browser blocks it.
			} else {
				// Dev mode: allow all (server is loopback-only anyway).
				w.Header().Set("Access-Control-Allow-Origin", "*")
			}

			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Request-ID, X-API-Key, X-Signature, X-Timestamp, X-Session-Token, X-Nonce, X-Challenge, X-Challenge-Solution")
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
			if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/api/v1/download/") {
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

// rateLimiter implements a per-IP sliding-window rate limiter.
type rateLimiter struct {
	mu              sync.Mutex
	window          time.Duration
	limit           int
	maxIPs          int
	requests        map[string][]time.Time
	overflowWarning sync.Once
}

// RateLimit enforces a per-IP request budget per minute.
// Accepts a context to allow stopping the background cleanup goroutine.
func RateLimit(ctx context.Context, rpm int) Middleware {
	rl := &rateLimiter{
		window:   time.Minute,
		limit:    rpm,
		maxIPs:   100000,
		requests: make(map[string][]time.Time),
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
			if rl.limit <= 0 {
				next.ServeHTTP(w, r)
				return
			}
			ip := clientIP(r)
			if !rl.allow(ip) {
				WriteError(w, http.StatusTooManyRequests, "rate_limited", "too many requests", 0)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// allow reports whether an IP may make another request within the window.
func (rl *rateLimiter) allow(ip string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	// Fail-closed if too many unique IPs tracked (prevent OOM under DDoS).
	if len(rl.requests) > rl.maxIPs {
		rl.overflowWarning.Do(func() {
			slog.Warn("rate limiter: IP table overflow, denying new IPs",
				slog.Int("tracked_ips", len(rl.requests)),
				slog.Int("max_ips", rl.maxIPs),
			)
		})
		return false
	}

	now := time.Now()
	cutoff := now.Add(-rl.window)

	times := rl.requests[ip]
	kept := times[:0]
	for _, t := range times {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}

	if len(kept) >= rl.limit {
		rl.requests[ip] = kept
		return false
	}

	rl.requests[ip] = append(kept, now)
	return true
}

// cleanup drops buckets with no recent activity.
func (rl *rateLimiter) cleanup() {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	cutoff := time.Now().Add(-rl.window)
	for ip, times := range rl.requests {
		fresh := false
		for _, t := range times {
			if t.After(cutoff) {
				fresh = true
				break
			}
		}
		if !fresh {
			delete(rl.requests, ip)
		}
	}
}

// clientIP extracts the client IP from RemoteAddr directly.
// This server binds to 127.0.0.1 only — X-Forwarded-For and X-Real-IP are
// NOT trusted since there is no reverse proxy in front of this service.
func clientIP(r *http.Request) string {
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
