package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"fetchmoona/internal/cache"
	"fetchmoona/internal/config"
	"fetchmoona/internal/download"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/httpx"
	"fetchmoona/internal/httpx/cookie"
	"fetchmoona/internal/workspace"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupTestServer(t *testing.T) http.Handler {
	t.Helper()
	dir := t.TempDir()
	workspace.SetRoot(dir)

	cfg := config.Config{
		RateLimitRPM:    0,
		BodySizeLimitMB: 10,
	}
	client := httpx.NewClient(httpx.WithAllowPrivate())
	pool := cookie.NewPool()
	registry := extract.NewRegistry(30 * time.Second)
	dlCfg := download.DefaultConfig()
	dlCfg.OutputDir = dir
	engine := download.NewEngine(client, dlCfg)
	c, _ := cache.New(dir+"/cache", 5*time.Minute, 10)

	srv := NewServer(cfg, slog.Default(), registry, engine, pool, c, client, "test")
	return srv.Handler(context.Background())
}

func TestHealth(t *testing.T) {
	handler := setupTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	var resp Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.True(t, resp.OK)
}

func TestExtract_BadRequest(t *testing.T) {
	handler := setupTestServer(t)

	// Missing URL
	body := `{"url":""}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Invalid JSON
	req = httptest.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewBufferString("{invalid"))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestExtract_UnsupportedPlatform(t *testing.T) {
	handler := setupTestServer(t)
	body := `{"url":"https://example.com/unknown"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	var resp Response
	json.Unmarshal(rec.Body.Bytes(), &resp)
	assert.Equal(t, "unsupported_platform", resp.Error)
}

func TestExtract_SSRFBlocked(t *testing.T) {
	handler := setupTestServer(t)
	body := `{"url":"http://169.254.169.254/metadata"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestDownload_BadRequest(t *testing.T) {
	handler := setupTestServer(t)

	body := `{"url":""}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/download", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestDownload_SSRFBlocked(t *testing.T) {
	handler := setupTestServer(t)
	body := `{"url":"http://10.0.0.1/secret"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/download", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestMerge_BadRequest(t *testing.T) {
	handler := setupTestServer(t)

	// Missing video_url
	body := `{"audio_url":"https://cdn.com/a.m4a"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/merge", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestMerge_SSRFBlocked(t *testing.T) {
	handler := setupTestServer(t)
	body := `{"video_url":"http://192.168.1.1/v.mp4","audio_url":"https://cdn.com/a.m4a"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/merge", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestConvert_BadRequest(t *testing.T) {
	handler := setupTestServer(t)

	// Missing format
	body := `{"url":"https://cdn.com/v.mp4"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/convert", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestCookies_AddAndList(t *testing.T) {
	handler := setupTestServer(t)

	// Add
	body := `{"domain":"test.com","cookies":"session=abc; token=xyz"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/cookies", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	var addResp Response
	json.Unmarshal(rec.Body.Bytes(), &addResp)
	assert.True(t, addResp.OK)

	// List
	req = httptest.NewRequest(http.MethodGet, "/api/v1/cookies", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestCookies_DeleteNotFound(t *testing.T) {
	handler := setupTestServer(t)
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/cookies/nonexistent-id", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestDownload_StatusNotFound(t *testing.T) {
	handler := setupTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/download/nonexistent", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}
