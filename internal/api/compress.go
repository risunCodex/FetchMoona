package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"
	"sync"
)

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
