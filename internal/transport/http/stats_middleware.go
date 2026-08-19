package http

import (
	"net/http"
	"strings"
	"time"

	"fetchmoona/internal/accounts"
)

// statsResponseWriter wraps http.ResponseWriter to capture the status code.
type statsResponseWriter struct {
	http.ResponseWriter
	statusCode int
	written    bool
}

func (w *statsResponseWriter) WriteHeader(code int) {
	if !w.written {
		w.statusCode = code
		w.written = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statsResponseWriter) Write(b []byte) (int, error) {
	if !w.written {
		w.statusCode = http.StatusOK
		w.written = true
	}
	return w.ResponseWriter.Write(b)
}

// StatsMiddleware records every request to the stat flusher.
// Non-blocking — enqueues to the bounded flusher channel.
func StatsMiddleware(flusher *accounts.StatFlusher, channel string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			sw := &statsResponseWriter{ResponseWriter: w, statusCode: http.StatusOK}
			next.ServeHTTP(sw, r)
			elapsed := time.Since(start)

			// Determine error info from response
			errorCode := ""
			errorReason := ""
			if sw.statusCode >= 400 {
				errorCode = classifyHTTPError(sw.statusCode)
				errorReason = http.StatusText(sw.statusCode)
			}

			flusher.Record(accounts.StatRecord{
				EventType:   accounts.StatRequest,
				IP:          clientIP(r),
				UserAgent:   r.UserAgent(),
				TLSVersion:  tlsVersionString(r),
				HTTPVersion: r.Proto,
				Method:      r.Method,
				Route:       r.URL.Path,
				StatusCode:  sw.statusCode,
				ErrorCode:   errorCode,
				ErrorReason: errorReason,
				ResponseMs:  int(elapsed.Milliseconds()),
				Channel:     channel,
			})

			// Also record as visitor for page loads (GET non-API)
			if r.Method == http.MethodGet && channel == "web" && !isAPIPath(r.URL.Path) {
				flusher.Record(accounts.StatRecord{
					EventType: accounts.StatVisitor,
					IP:        clientIP(r),
					UserAgent: r.UserAgent(),
					Channel:   channel,
				})
			}

			// Record extraction/download as specific event types
			if sw.statusCode < 400 && r.Method == http.MethodPost {
			evt := classifyPostEvent(r.URL.Path)
			if evt != "" {
				flusher.Record(accounts.StatRecord{
					EventType: evt,
					IP:        clientIP(r),
					UserAgent: r.UserAgent(),
					Channel:   channel,
				})
			}
			}
		})
	}
}

func isAPIPath(path string) bool {
	return len(path) >= 4 && path[:4] == "/api"
}

func tlsVersionString(r *http.Request) string {
	if r.TLS == nil {
		return ""
	}
	switch r.TLS.Version {
	case 0x0304:
		return "TLS 1.3"
	case 0x0303:
		return "TLS 1.2"
	case 0x0302:
		return "TLS 1.1"
	case 0x0301:
		return "TLS 1.0"
	default:
		return "unknown"
	}
}

func classifyHTTPError(status int) string {
	switch {
	case status == 400:
		return "ERR_BAD_REQUEST"
	case status == 401:
		return "ERR_UNAUTHORIZED"
	case status == 403:
		return "ERR_FORBIDDEN"
	case status == 404:
		return "ERR_NOT_FOUND"
	case status == 429:
		return "ERR_RATE_LIMITED"
	case status >= 500:
		return "ERR_INTERNAL"
	default:
		return "ERR_UNKNOWN"
	}
}

func classifyPostEvent(path string) accounts.StatEventType {
	if strings.HasSuffix(path, "/extract") {
		return accounts.StatExtraction
	}
	if strings.HasSuffix(path, "/download") {
		return accounts.StatDownload
	}
	return ""
}


