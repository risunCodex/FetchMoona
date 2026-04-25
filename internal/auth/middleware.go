package auth

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"fetchmoona/internal/api/middleware"
)

func HMACMiddleware(auth *HMACAuthenticator) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := auth.Verify(r); err != nil {
				writeAuthError(w, r, http.StatusUnauthorized, err)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func APIKeyMiddleware(keys KeyStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apiKey := strings.TrimSpace(r.Header.Get("X-API-Key"))
			if apiKey == "" {
				writeAuthError(w, r, http.StatusUnauthorized, ErrMissingAPIKey)
				return
			}
			if _, err := keys.GetSecret(apiKey); err != nil {
				writeAuthError(w, r, http.StatusUnauthorized, err)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func JWTMiddleware(auth *JWTAuthenticator) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := extractBearerToken(r)
			if token == "" {
				if cookie, err := r.Cookie("session"); err == nil {
					token = cookie.Value
				}
			}

			if token == "" {
				writeAuthError(w, r, http.StatusUnauthorized, ErrMissingToken)
				return
			}

			if _, err := auth.Verify(token); err != nil {
				writeAuthError(w, r, http.StatusUnauthorized, err)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func extractBearerToken(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ")
	}
	return ""
}

func writeAuthError(w http.ResponseWriter, r *http.Request, status int, err error) {
	errorPayload := map[string]any{
		"kind":    "auth_error",
		"code":    authErrorCode(err),
		"message": err.Error(),
	}
	if requestID := middleware.FromContext(r.Context()); requestID != "" {
		errorPayload["request_id"] = requestID
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success":          false,
		"response_time_ms": authResponseTimeMS(r),
		"error":            errorPayload,
	})
}

func authErrorCode(err error) string {
	switch err {
	case ErrMissingAuthHeaders:
		return "missing_auth_headers"
	case ErrMissingAPIKey:
		return "missing_api_key"
	case ErrInvalidAPIKey:
		return "invalid_api_key"
	case ErrInvalidTimestamp:
		return "invalid_timestamp"
	case ErrTimestampExpired:
		return "timestamp_expired"
	case ErrTimestampInFuture:
		return "timestamp_in_future"
	case ErrNonceReused:
		return "nonce_reused"
	case ErrInvalidSignature:
		return "invalid_signature"
	case ErrMissingToken:
		return "missing_token"
	case ErrInvalidToken:
		return "invalid_token"
	case ErrInvalidIssuer:
		return "invalid_issuer"
	case ErrInvalidAudience:
		return "invalid_audience"
	case ErrInvalidSubject:
		return "invalid_subject"
	default:
		return "unauthorized"
	}
}

func authResponseTimeMS(r *http.Request) int64 {
	if r == nil {
		return 0
	}
	startedAt := middleware.StartedAtFromContext(r.Context())
	if startedAt.IsZero() {
		return 0
	}
	return time.Since(startedAt).Milliseconds()
}
