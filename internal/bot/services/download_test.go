package services

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fetchmoona/internal/bot/config"
)

func TestExtractUsesConfiguredBotUserAgent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != "DownAriaBot-Test/3.0" {
			t.Fatalf("User-Agent = %q", r.Header.Get("User-Agent"))
		}
		if r.Header.Get("X-API-Key") != "secret-key" {
			t.Fatalf("X-API-Key = %q", r.Header.Get("X-API-Key"))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": true,
			"data": map[string]any{
				"title":    "Clip",
				"platform": "youtube",
				"media": []map[string]any{{
					"sources": []map[string]any{{
						"quality":         "720p",
						"url":             "https://example.com/video.mp4",
						"file_size_bytes": 123,
					}},
				}},
			},
		})
	}))
	defer server.Close()

	svc := NewDownloadService(&config.Config{
		BotUserAgent:    "DownAriaBot-Test/3.0",
		FetchmoonaURL:   server.URL,
		FetchmoonaKey:   "secret-key",
		DownloadTimeout: 5 * time.Second,
		MaxFileSize:     30 * 1024 * 1024,
	})

	media, err := svc.Extract(context.Background(), "https://example.com/post")
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if media == nil || len(media.Formats) != 1 {
		t.Fatalf("Extract() media = %#v", media)
	}
}

func TestExtractReturnsBackendObjectErrorMessage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": false,
			"error": map[string]any{
				"kind":    "auth_required",
				"code":    "auth_required",
				"message": "content requires authentication",
			},
		})
	}))
	defer server.Close()

	svc := NewDownloadService(&config.Config{
		FetchmoonaURL:   server.URL,
		DownloadTimeout: 5 * time.Second,
		MaxFileSize:     30 * 1024 * 1024,
	})

	media, err := svc.Extract(context.Background(), "https://example.com/private-post")
	if err == nil {
		t.Fatal("Extract() error = nil, want auth error")
	}
	if media != nil {
		t.Fatalf("Extract() media = %#v, want nil", media)
	}
	if err.Error() != "content requires authentication" {
		t.Fatalf("Extract() error = %q", err.Error())
	}
}

func TestExtractKeepsBackwardCompatibleStringErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success": false,
			"error":   "upstream extraction failed",
		})
	}))
	defer server.Close()

	svc := NewDownloadService(&config.Config{
		FetchmoonaURL:   server.URL,
		DownloadTimeout: 5 * time.Second,
		MaxFileSize:     30 * 1024 * 1024,
	})

	_, err := svc.Extract(context.Background(), "https://example.com/post")
	if err == nil {
		t.Fatal("Extract() error = nil, want string error")
	}
	if err.Error() != "upstream extraction failed" {
		t.Fatalf("Extract() error = %q", err.Error())
	}
}

func TestPrepareDownloadBlocksOversizeFromRemoteSize(t *testing.T) {
	var getCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			getCalls.Add(1)
		}
		w.Header().Set("Content-Length", "32505856")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	svc := NewDownloadService(&config.Config{
		BotUserAgent:    "DownAriaBot-Test/1.0",
		MaxFileSize:     30 * 1024 * 1024,
		DownloadTimeout: 5 * time.Second,
	})

	prepared, err := svc.PrepareDownload(context.Background(), &Media{Title: "Clip", Platform: "youtube"}, Format{Quality: "720p", URL: server.URL}, "https://example.com/post")
	if err != nil {
		t.Fatalf("PrepareDownload() error = %v", err)
	}
	if prepared == nil {
		t.Fatal("PrepareDownload() returned nil")
	}
	if prepared.FilePath != "" {
		t.Fatalf("FilePath = %q, want empty", prepared.FilePath)
	}
	if prepared.SizeBytes != 32505856 {
		t.Fatalf("SizeBytes = %d", prepared.SizeBytes)
	}
	if getCalls.Load() != 0 {
		t.Fatalf("GET calls = %d, want 0", getCalls.Load())
	}
}

func TestPrepareDownloadDownloadsWhenSizeUnknownAndUsesUserAgent(t *testing.T) {
	var userAgents []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userAgents = append(userAgents, r.Header.Get("User-Agent"))
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Content-Disposition", `attachment; filename="clip.mp4"`)
		_, _ = io.WriteString(w, strings.Repeat("a", 12))
	}))
	defer server.Close()

	svc := NewDownloadService(&config.Config{
		BotUserAgent:    "DownAriaBot-Test/2.0",
		MaxFileSize:     30 * 1024 * 1024,
		DownloadTimeout: 5 * time.Second,
	})

	prepared, err := svc.PrepareDownload(context.Background(), &Media{Title: "Clip", Platform: "youtube"}, Format{Quality: "720p", URL: server.URL}, "https://example.com/post")
	if err != nil {
		t.Fatalf("PrepareDownload() error = %v", err)
	}
	defer svc.CleanupPreparedDownload(prepared)

	if prepared == nil || prepared.FilePath == "" {
		t.Fatal("PrepareDownload() did not create a local file")
	}
	if prepared.SizeBytes != 12 {
		t.Fatalf("SizeBytes = %d, want 12", prepared.SizeBytes)
	}
	if prepared.FileName != "clip.mp4" {
		t.Fatalf("FileName = %q", prepared.FileName)
	}
	for _, ua := range userAgents {
		if ua != "DownAriaBot-Test/2.0" {
			t.Fatalf("User-Agent = %q", ua)
		}
	}
}

func TestBuildFileNameKeepsKnownExtensionWhenContentTypeFallsBackToBin(t *testing.T) {
	name := buildFileName(&Media{Filename: "clip.mp4"}, Format{URL: "https://example.com/download"}, &http.Response{Header: make(http.Header)})
	if name != "clip.mp4" {
		t.Fatalf("buildFileName() = %q, want %q", name, "clip.mp4")
	}
}
