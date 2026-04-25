package api

import (
	"io"
	"net/http"
	"strings"
	"time"

	"fetchmoona/internal/extract"
)

const proxyResponseHeaderTimeout = 20 * time.Second

func handleProxy(options RouterOptions) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		targetURL := strings.TrimSpace(r.URL.Query().Get("url"))
		if targetURL == "" {
			writeError(w, r, extract.WrapCode(extract.KindInvalidInput, "proxy_url_required", "url parameter is required", false, nil))
			return
		}

		if options.Security.Guard != nil {
			if _, err := options.Security.Guard.Validate(r.Context(), targetURL); err != nil {
				writeError(w, r, extract.WrapCode(extract.KindInvalidInput, "proxy_url_blocked", "requested url is blocked", false, err))
				return
			}
		}

		if options.OutboundClient == nil {
			writeError(w, r, extract.WrapCode(extract.KindInternal, "proxy_client_unavailable", "outbound client is not configured", false, nil))
			return
		}

		// Build upstream request
		// We use a context without timeout for streaming if needed, but the client might have its own.
		// However, for media streaming, we typically want to respect the client's connection.
		ctx := r.Context()

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			writeError(w, r, extract.WrapCode(extract.KindInternal, "proxy_request_build_failed", "failed to build upstream request", false, err))
			return
		}

		// Forward important headers
		copyHeader(req.Header, r.Header, "Range")
		copyHeader(req.Header, r.Header, "Accept")

		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36")

		// Execute request
		// We use the HTTPClient directly to have full control over the response
		resp, err := proxyHTTPClient(options.OutboundClient.HTTPClientWithoutTimeout()).Do(req)
		if err != nil {
			writeError(w, r, extract.WrapCode(extract.KindUpstreamFailure, "proxy_request_failed", "failed to fetch upstream media", true, err))
			return
		}
		defer resp.Body.Close()

		// Forward response headers
		copyHeader(w.Header(), resp.Header, "Content-Type")
		copyHeader(w.Header(), resp.Header, "Content-Length")
		copyHeader(w.Header(), resp.Header, "Content-Range")
		copyHeader(w.Header(), resp.Header, "Accept-Ranges")
		copyHeader(w.Header(), resp.Header, "ETag")
		copyHeader(w.Header(), resp.Header, "Last-Modified")
		copyHeader(w.Header(), resp.Header, "Cache-Control")

		// If it's a redirect, we might want to handle it, but http.Client already does by default.
		// If we get a non-2xx/206 status, we should probably forward it or error out.
		if resp.StatusCode >= 400 {
			w.WriteHeader(resp.StatusCode)
			_, _ = io.Copy(w, io.LimitReader(resp.Body, 64*1024))
			return
		}

		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}
}

func proxyHTTPClient(base *http.Client) *http.Client {
	if base == nil {
		return &http.Client{}
	}
	cloned := *base
	if transport, ok := base.Transport.(*http.Transport); ok {
		transportClone := transport.Clone()
		if transportClone.ResponseHeaderTimeout <= 0 || transportClone.ResponseHeaderTimeout > proxyResponseHeaderTimeout {
			transportClone.ResponseHeaderTimeout = proxyResponseHeaderTimeout
		}
		cloned.Transport = transportClone
	}
	cloned.Timeout = 0
	return &cloned
}

func copyHeader(dst, src http.Header, key string) {
	if val := src.Get(key); val != "" {
		dst.Set(key, val)
	}
}
