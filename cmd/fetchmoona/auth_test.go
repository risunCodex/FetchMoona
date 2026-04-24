package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"log/slog"

	"fetchmoona/internal/api"
	apimiddleware "fetchmoona/internal/api/middleware"
	"fetchmoona/internal/config"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/media"
	"fetchmoona/internal/storage"
)

// Mock services
type mockExtractService struct{}

func (m *mockExtractService) Extract(ctx context.Context, url string, opts extract.ExtractOptions) (*extract.Result, error) {
	return &extract.Result{
		Platform: "twitter",
		Media:    []extract.MediaItem{},
	}, nil
}

type mockDownloadService struct{}

func (m *mockDownloadService) Download(ctx context.Context, req media.DownloadRequest, update func(storage.JobUpdate)) (*media.DownloadResult, error) {
	return nil, fmt.Errorf("not implemented in test")
}

type mockMergeService struct{}

func (m *mockMergeService) Merge(ctx context.Context, req media.MergeRequest, update func(storage.JobUpdate)) (*media.MergeResult, error) {
	return nil, fmt.Errorf("not implemented in test")
}

type mockJobService struct{}

func (m *mockJobService) Create(jobType string, runner storage.JobRunner) (*storage.Job, error) {
	return nil, fmt.Errorf("not implemented in test")
}

func (m *mockJobService) Get(id string) (*storage.Job, error) {
	return nil, fmt.Errorf("not implemented in test")
}

func (m *mockJobService) Artifact(id string) (*storage.Job, *storage.Artifact, error) {
	return nil, nil, fmt.Errorf("not implemented in test")
}

func (m *mockJobService) ActiveCount() int {
	return 0
}

func TestResolveAuthMode(t *testing.T) {
	t.Run("no auth", func(t *testing.T) {
		mode, err := resolveAuthMode(config.AuthConfig{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if mode.EnableJWT || mode.EnableAPIKey {
			t.Fatalf("unexpected mode: %+v", mode)
		}
	})

	t.Run("jwt only", func(t *testing.T) {
		mode, err := resolveAuthMode(config.AuthConfig{JWTSecret: "secret", WebBootstrapSecret: "web-bootstrap-secret", WebClientIDs: []string{"downaria-web"}, JWTExpiry: time.Hour})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !mode.EnableJWT || mode.EnableAPIKey {
			t.Fatalf("unexpected mode: %+v", mode)
		}
	})

	t.Run("api key only", func(t *testing.T) {
		mode, err := resolveAuthMode(config.AuthConfig{APIKeysJSON: `[{"key":"k","secret":"s","name":"n"}]`})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if mode.EnableJWT || !mode.EnableAPIKey {
			t.Fatalf("unexpected mode: %+v", mode)
		}
	})

	t.Run("jwt without clients", func(t *testing.T) {
		_, err := resolveAuthMode(config.AuthConfig{JWTSecret: "secret", WebBootstrapSecret: "web-bootstrap-secret", JWTExpiry: time.Hour})
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("jwt without bootstrap secret", func(t *testing.T) {
		_, err := resolveAuthMode(config.AuthConfig{JWTSecret: "secret", WebClientIDs: []string{"downaria-web"}, JWTExpiry: time.Hour})
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("jwt with weak bootstrap secret", func(t *testing.T) {
		_, err := resolveAuthMode(config.AuthConfig{JWTSecret: "secret", WebBootstrapSecret: "short", WebClientIDs: []string{"downaria-web"}, JWTExpiry: time.Hour})
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("clients without jwt secret", func(t *testing.T) {
		_, err := resolveAuthMode(config.AuthConfig{WebClientIDs: []string{"downaria-web"}})
		if err == nil {
			t.Fatal("expected error")
		}
	})
}

func TestAuthFlowEndToEnd(t *testing.T) {
	baseHandler := api.NewMux(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)), &mockExtractService{}, &mockDownloadService{}, nil, &mockMergeService{}, api.RouterOptions{})
	handler, mode, err := setupAuthRoutes(config.Config{Auth: config.AuthConfig{
		APIKeysJSON:          `[{"key":"test-key","secret":"test-secret","name":"Test"}]`,
		JWTSecret:            "test-secret-key-256-bits-long-enough",
		WebBootstrapSecret:   "web-bootstrap-secret",
		WebSessionRateLimit:  2,
		WebSessionRateWindow: time.Minute,
		JWTIssuer:            "fetchmoona",
		JWTExpiry:            time.Hour,
		WebClientIDs:         []string{"downaria-web"},
		NonceTTL:             5 * time.Minute,
		TimestampMaxAge:      5 * time.Minute,
	}}, baseHandler)
	if err != nil {
		t.Fatalf("setupAuthRoutes() error = %v", err)
	}
	if !mode.EnableJWT || !mode.EnableAPIKey {
		t.Fatalf("unexpected auth mode: %+v", mode)
	}
	server := httptest.NewServer(apimiddleware.Chain(handler, apimiddleware.RequestID(), apimiddleware.Logging(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil))), apimiddleware.Recover(slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil)))))
	defer server.Close()

	t.Run("API key auth flow", func(t *testing.T) {
		body := []byte(`{"url":"https://twitter.com/user/status/123"}`)

		req, _ := http.NewRequest("POST", server.URL+"/api/v1/extract", bytes.NewReader(body))
		req.Header.Set("X-API-Key", "test-key")
		req.Header.Set("Content-Type", "application/json")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Errorf("expected status 200, got %d", resp.StatusCode)
		}
	})

	t.Run("API key required", func(t *testing.T) {
		req, _ := http.NewRequest("POST", server.URL+"/api/v1/extract", bytes.NewReader([]byte(`{"url":"https://twitter.com/user/status/123"}`)))
		req.Header.Set("Content-Type", "application/json")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("expected status 401, got %d", resp.StatusCode)
		}
	})

	t.Run("JWT auth flow", func(t *testing.T) {
		unauthorizedReq, _ := http.NewRequest("POST", server.URL+"/api/web/extract",
			bytes.NewReader([]byte(`{"url":"https://twitter.com/user/status/123"}`)))
		unauthorizedReq.Header.Set("Content-Type", "application/json")
		unauthorizedResp, err := http.DefaultClient.Do(unauthorizedReq)
		if err != nil {
			t.Fatalf("unauthorized request failed: %v", err)
		}
		defer unauthorizedResp.Body.Close()
		if unauthorizedResp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected unauthorized status 401, got %d", unauthorizedResp.StatusCode)
		}

		// Step 1: Create session
		sessionReq, _ := http.NewRequest("POST", server.URL+"/api/web/session",
			bytes.NewReader([]byte(`{"client_id":"downaria-web"}`)))
		sessionReq.Header.Set("Content-Type", "application/json")
		sessionReq.Header.Set(webBootstrapHeader, "web-bootstrap-secret")

		sessionResp, err := http.DefaultClient.Do(sessionReq)
		if err != nil {
			t.Fatalf("session request failed: %v", err)
		}
		defer sessionResp.Body.Close()

		if sessionResp.StatusCode != http.StatusOK {
			t.Errorf("expected status 200, got %d", sessionResp.StatusCode)
		}

		var sessionResult struct {
			Success bool `json:"success"`
			Data    struct {
				Token     string `json:"token"`
				ExpiresIn int64  `json:"expires_in"`
			} `json:"data"`
		}
		json.NewDecoder(sessionResp.Body).Decode(&sessionResult)

		if !sessionResult.Success {
			t.Fatal("session creation failed")
		}

		token := sessionResult.Data.Token
		if token == "" {
			t.Fatal("token is empty")
		}

		// Step 2: Use token
		extractReq, _ := http.NewRequest("POST", server.URL+"/api/web/extract",
			bytes.NewReader([]byte(`{"url":"https://twitter.com/user/status/123"}`)))
		extractReq.Header.Set("Content-Type", "application/json")
		extractReq.Header.Set("Authorization", "Bearer "+token)

		extractResp, err := http.DefaultClient.Do(extractReq)
		if err != nil {
			t.Fatalf("extract request failed: %v", err)
		}
		defer extractResp.Body.Close()

		if extractResp.StatusCode != http.StatusOK {
			t.Errorf("expected status 200, got %d", extractResp.StatusCode)
		}
	})

	t.Run("JWT bootstrap key required", func(t *testing.T) {
		sessionReq, _ := http.NewRequest("POST", server.URL+"/api/web/session",
			bytes.NewReader([]byte(`{"client_id":"downaria-web"}`)))
		sessionReq.Header.Set("Content-Type", "application/json")

		sessionResp, err := http.DefaultClient.Do(sessionReq)
		if err != nil {
			t.Fatalf("session request failed: %v", err)
		}
		defer sessionResp.Body.Close()

		if sessionResp.StatusCode != http.StatusUnauthorized {
			t.Errorf("expected status 401, got %d", sessionResp.StatusCode)
		}
	})

	t.Run("JWT bootstrap blocks cloudflare worker source", func(t *testing.T) {
		sessionReq, _ := http.NewRequest("POST", server.URL+"/api/web/session",
			bytes.NewReader([]byte(`{"client_id":"downaria-web"}`)))
		sessionReq.Header.Set("Content-Type", "application/json")
		sessionReq.Header.Set(webBootstrapHeader, "web-bootstrap-secret")
		sessionReq.Header.Set(cloudflareWorkerHeader, "mirror-zone.example")

		sessionResp, err := http.DefaultClient.Do(sessionReq)
		if err != nil {
			t.Fatalf("session request failed: %v", err)
		}
		defer sessionResp.Body.Close()

		if sessionResp.StatusCode != http.StatusForbidden {
			t.Errorf("expected status 403, got %d", sessionResp.StatusCode)
		}
	})

	t.Run("JWT bootstrap rate limited", func(t *testing.T) {
		for i := 0; i < 2; i++ {
			req, _ := http.NewRequest("POST", server.URL+"/api/web/session", bytes.NewReader([]byte(`{"client_id":"downaria-web"}`)))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(webBootstrapHeader, "web-bootstrap-secret")
			req.Header.Set("X-Forwarded-For", "198.51.100.10")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("session request failed: %v", err)
			}
			resp.Body.Close()
		}
		req, _ := http.NewRequest("POST", server.URL+"/api/web/session", bytes.NewReader([]byte(`{"client_id":"downaria-web"}`)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(webBootstrapHeader, "web-bootstrap-secret")
		req.Header.Set("X-Forwarded-For", "198.51.100.10")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("session request failed: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusTooManyRequests {
			t.Errorf("expected status 429, got %d", resp.StatusCode)
		}
	})
}
