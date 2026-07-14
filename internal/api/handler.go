package api

import (
	"context"
	"net/http"
	"time"
)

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
