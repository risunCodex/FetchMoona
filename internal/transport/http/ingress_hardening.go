package http

import (
	"context"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

// RequestIDAssign assigns a validated request ID to the context and response.
// Duplicate or malformed X-Request-ID values are replaced with a fresh UUID.
func RequestIDAssign() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := ""
			values := r.Header.Values("X-Request-ID")
			if len(values) == 1 {
				id = sanitizeRequestID(strings.TrimSpace(values[0]))
			}
			if id == "" {
				id = uuid.NewString()
			}
			w.Header().Set("X-Request-ID", id)
			ctx := context.WithValue(r.Context(), requestIDKey, id)
			copyHeader := r.Header.Clone()
			copyHeader.Del("X-Request-ID")
			copyHeader.Set("X-Request-ID", id)
			r2 := r.Clone(ctx)
			r2.Header = copyHeader
			next.ServeHTTP(w, r2)
		})
	}
}

// SecurityHeadersHardened sets defensive headers including Permissions-Policy.
func SecurityHeadersHardened() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
			h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
			next.ServeHTTP(w, r)
		})
	}
}

// CORSHardened restricts cross-origin access to exact normalized origins.
// In dev mode (no origins) it allows all, matching loopback-only deployments.
func CORSHardened(allowedOrigin string) Middleware {
	origins := normalizeOrigins(allowedOrigin)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			matched := false
			if len(origins) > 0 {
				if origin != "" {
					for _, o := range origins {
						if origin == o {
							w.Header().Set("Access-Control-Allow-Origin", origin)
							w.Header().Add("Vary", "Origin")
							matched = true
							break
						}
					}
				}
			} else {
				w.Header().Set("Access-Control-Allow-Origin", "*")
				matched = true
			}
			if r.Method == http.MethodOptions {
				if !matched && origin != "" {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Request-ID, X-User-API-Key")
				w.Header().Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// normalizeOrigins trims, drops trailing slashes, and validates http(s) origins.
func normalizeOrigins(allowed string) []string {
	var out []string
	for _, raw := range strings.Split(allowed, ",") {
		o := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), "/"))
		if o == "" || (!strings.HasPrefix(o, "http://") && !strings.HasPrefix(o, "https://")) {
			continue
		}
		out = append(out, o)
	}
	return out
}
