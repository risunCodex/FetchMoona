package api

import (
	"context"
	"net/http"
	"time"
)

// contextKey is an unexported type for context keys in this package.
type contextKey int

const startTimeKey contextKey = iota

// withStartTime stores the request start time in the context.
func withStartTime(ctx context.Context) context.Context {
	return context.WithValue(ctx, startTimeKey, time.Now())
}

// elapsedFromCtx returns milliseconds since the start time stored in context.
// Falls back to 0 if no start time is present.
func elapsedFromCtx(ctx context.Context) int64 {
	if start, ok := ctx.Value(startTimeKey).(time.Time); ok {
		return time.Since(start).Milliseconds()
	}
	return 0
}

// startTimeFromCtx returns the start time stored in context (for logging duration).
func startTimeFromCtx(ctx context.Context) time.Time {
	if start, ok := ctx.Value(startTimeKey).(time.Time); ok {
		return start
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
