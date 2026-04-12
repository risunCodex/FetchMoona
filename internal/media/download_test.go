package media

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"fetchmoona/internal/outbound"
)

func TestBuildHeadersIncludesRefererAndOrigin(t *testing.T) {
	headers := buildHeaders(DownloadRequest{UserAgent: "ua", CookieHeader: "sid=1", Referer: "https://www.eporner.com/video/demo", Origin: "https://www.eporner.com"})
	if headers["Referer"] != "https://www.eporner.com/video/demo" {
		t.Fatalf("referer = %q", headers["Referer"])
	}
	if headers["Origin"] != "https://www.eporner.com" {
		t.Fatalf("origin = %q", headers["Origin"])
	}
}

func TestPreflightReturnsFinalURL(t *testing.T) {
	media := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = io.WriteString(w, "x")
	}))
	defer media.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, media.URL+"/file.mp4", http.StatusFound)
	}))
	defer redirect.Close()
	client := outbound.NewHTTPClient(nil, outbound.HTTPClientOptions{Client: redirect.Client()})
	dl := NewDownloader(client, 0, "")
	result, err := dl.Preflight(context.Background(), DownloadRequest{URL: redirect.URL})
	if err != nil {
		t.Fatalf("Preflight() error = %v", err)
	}
	if result.FinalURL == "" || result.FinalURL == redirect.URL {
		t.Fatalf("final url = %q", result.FinalURL)
	}
}
