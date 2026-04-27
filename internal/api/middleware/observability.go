package middleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fetchmoona/internal/requestctx"
	"log/slog"
	"net/http"
	"time"
)

type responseRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (r *responseRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *responseRecorder) Write(data []byte) (int, error) {
	written, err := r.ResponseWriter.Write(data)
	r.bytes += int64(written)
	return written, err
}

func RequestID() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			buf := make([]byte, 8)
			if _, err := rand.Read(buf); err != nil {
				buf = []byte("00000000")
			}
			requestID := hex.EncodeToString(buf)
			w.Header().Set("X-Request-ID", requestID)
			ctx := requestctx.WithRequestID(r.Context(), requestID)
			ctx = requestctx.WithStartedAt(ctx, time.Now())
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func FromContext(ctx context.Context) string {
	return requestctx.RequestID(ctx)
}

func StartedAtFromContext(ctx context.Context) time.Time {
	return requestctx.StartedAt(ctx)
}

func WithResponseMetrics(ctx context.Context, status int, bytes int64) context.Context {
	return requestctx.WithResponseMetrics(ctx, status, bytes)
}

func ResponseStatusFromContext(ctx context.Context) int {
	return requestctx.ResponseStatus(ctx)
}

func ResponseBytesFromContext(ctx context.Context) int64 {
	return requestctx.ResponseBytes(ctx)
}

func Logging(logger *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			startedAt := time.Now()
			recorder := &responseRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(recorder, r)
			logger.Info("http_request", slog.String("request_id", FromContext(r.Context())), slog.String("method", r.Method), slog.String("path", r.URL.Path), slog.Int("status", recorder.status), slog.Duration("duration", time.Since(startedAt)))
		})
	}
}

func Recover(logger *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if recovered := recover(); recovered != nil {
					logger.Error("panic recovered", slog.String("request_id", FromContext(r.Context())), slog.Any("panic", recovered))
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					w.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error": map[string]any{"kind": "internal", "code": "panic_recovered", "message": "internal server error", "request_id": FromContext(r.Context())}})
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}
