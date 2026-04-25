package api

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fetchmoona/internal/outbound"
)

func TestProxyHTTPClientSetsResponseHeaderTimeout(t *testing.T) {
	baseTransport := &http.Transport{ResponseHeaderTimeout: 0}
	baseClient := &http.Client{Transport: baseTransport, Timeout: 45 * time.Second}
	proxyClient := proxyHTTPClient(baseClient)

	if proxyClient == baseClient {
		t.Fatal("expected cloned client instance")
	}
	transport, ok := proxyClient.Transport.(*http.Transport)
	if !ok {
		t.Fatal("expected transport clone")
	}
	if transport.ResponseHeaderTimeout != proxyResponseHeaderTimeout {
		t.Fatalf("response header timeout = %v, want %v", transport.ResponseHeaderTimeout, proxyResponseHeaderTimeout)
	}
	if proxyClient.Timeout != 0 {
		t.Fatalf("timeout = %v, want 0", proxyClient.Timeout)
	}
	if baseTransport.ResponseHeaderTimeout != 0 {
		t.Fatalf("base transport mutated: %v", baseTransport.ResponseHeaderTimeout)
	}
}

func TestProxyEndpoint(t *testing.T) {
	// Mock upstream server
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=0-4" {
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Content-Range", "bytes 0-4/10")
			w.WriteHeader(http.StatusPartialContent)
			w.Write([]byte("video"))
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("image-data"))
	}))
	defer upstream.Close()

	guard, _ := outbound.NewGuard(nil, outbound.Options{})
	httpClient := outbound.NewHTTPClient(nil, outbound.HTTPClientOptions{}) // Use no guard for client in test

	router := NewRouter(slog.Default(), nil, nil, nil, nil, RouterOptions{
		Security:       SecurityOptions{Guard: nil}, // Use no guard for router in test to allow mock server
		OutboundClient: httpClient,
	})

	t.Run("basic proxy", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/proxy?url="+upstream.URL, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if rec.Header().Get("Content-Type") != "image/jpeg" {
			t.Fatalf("content-type = %q", rec.Header().Get("Content-Type"))
		}
		if rec.Body.String() != "image-data" {
			t.Fatalf("body = %q", rec.Body.String())
		}
	})

	t.Run("range request proxy", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/proxy?url="+upstream.URL, nil)
		req.Header.Set("Range", "bytes=0-4")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusPartialContent {
			t.Fatalf("status = %d, want 206", rec.Code)
		}
		if rec.Header().Get("Content-Range") != "bytes 0-4/10" {
			t.Fatalf("content-range = %q", rec.Header().Get("Content-Range"))
		}
		if rec.Body.String() != "video" {
			t.Fatalf("body = %q", rec.Body.String())
		}
	})

	t.Run("blocked url proxy", func(t *testing.T) {
		blockedRouter := NewRouter(slog.Default(), nil, nil, nil, nil, RouterOptions{
			Security:       SecurityOptions{Guard: guard},
			OutboundClient: httpClient,
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/proxy?url=http://localhost:1234", nil)
		rec := httptest.NewRecorder()
		blockedRouter.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "proxy_url_blocked") {
			t.Fatalf("body = %q", rec.Body.String())
		}
	})
}
