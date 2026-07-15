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
		DownloadDir:     dir,
		HMACSecret:      testHMACSecret,
		HMACMaxAge:      5 * time.Minute,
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

	srv := NewServer(cfg, slog.Default(), registry, engine, pool, c, client, "test", &testAccountStore{})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return srv.Handler(ctx)
}

func TestHealth(t *testing.T) {
	handler := setupTestServer(t)

	// Legacy /health still works
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	var resp Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.True(t, resp.OK)

	// Liveness always returns 200
	req = httptest.NewRequest(http.MethodGet, "/health/live", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	// Readiness returns structured component status wrapped in Response envelope.
	// With an empty extractor registry, extractors report down.
	req = httptest.NewRequest(http.MethodGet, "/health/ready", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	var healthResp Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &healthResp))
	assert.False(t, healthResp.OK)

	// The inner data is the ReadinessReport.
	dataJSON, _ := json.Marshal(healthResp.Data)
	var report ReadinessReport
	require.NoError(t, json.Unmarshal(dataJSON, &report))
	assert.False(t, report.OK)
	// Storage should be up (temp dir is writable).
	assert.Equal(t, "up", report.Components["storage"].Status)
	// Extractors report down with an empty registry.
	assert.Equal(t, "down", report.Components["extractors"].Status)
	// Postgres reports up when no pool is configured.
	assert.Equal(t, "up", report.Components["postgres"].Status)
}

func TestOperatorRuntimeIngressUsesHMACMux(t *testing.T) {
	handler := setupTestServer(t)

	// The operator prefix must enter the HMAC-protected Nuxt mux. A missing
	// signature is therefore rejected as 401; a root-mux 404 would mean the
	// route is unreachable even for a correctly authenticated operator.
	req := httptest.NewRequest(http.MethodGet, "/v1/internal/operator/runtime/tasks", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestExtract_BadRequest(t *testing.T) {
	handler := setupTestServer(t)

	// Missing URL
	body := `{"url":""}`
	req := httptest.NewRequest(http.MethodPost, "/v1/extract", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Invalid JSON
	req = httptest.NewRequest(http.MethodPost, "/v1/extract", bytes.NewBufferString("{invalid"))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestExtract_UnsupportedPlatform(t *testing.T) {
	handler := setupTestServer(t)
	body := `{"url":"https://example.com/unknown"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/extract", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	var resp Response
	json.Unmarshal(rec.Body.Bytes(), &resp)
	assert.Equal(t, "bad_request", resp.Error)
}

func TestExtract_SSRFBlocked(t *testing.T) {
	handler := setupTestServer(t)
	body := `{"url":"http://169.254.169.254/metadata"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/extract", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestDownload_BadRequest(t *testing.T) {
	handler := setupTestServer(t)

	body := `{"url":""}`
	req := httptest.NewRequest(http.MethodPost, "/v1/download", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestDownload_SSRFBlocked(t *testing.T) {
	handler := setupTestServer(t)
	body := `{"url":"http://10.0.0.1/secret"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/download", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestMerge_BadRequest(t *testing.T) {
	handler := setupTestServer(t)

	// Missing video_url
	body := `{"audio_url":"https://cdn.com/a.m4a"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/merge", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestMerge_SSRFBlocked(t *testing.T) {
	handler := setupTestServer(t)
	body := `{"video_url":"http://192.168.1.1/v.mp4","audio_url":"https://cdn.com/a.m4a"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/merge", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestConvert_BadRequest(t *testing.T) {
	handler := setupTestServer(t)

	// Missing format
	body := `{"url":"https://cdn.com/v.mp4"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/convert", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestCookies_AddAndList(t *testing.T) {
	handler := setupTestServer(t)

	// Add
	body := `{"domain":"test.com","cookies":"session=abc; token=xyz"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/cookies", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	var addResp Response
	json.Unmarshal(rec.Body.Bytes(), &addResp)
	assert.True(t, addResp.OK)

	// List
	req = httptest.NewRequest(http.MethodGet, "/v1/cookies", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestCookies_DeleteNotFound(t *testing.T) {
	handler := setupTestServer(t)
	req := httptest.NewRequest(http.MethodDelete, "/v1/cookies/nonexistent-id", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestDownload_StatusNotFound(t *testing.T) {
	handler := setupTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/v1/download/nonexistent", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestIngressContracts_ProgrammaticRoutesNeedNoInternalHeaders(t *testing.T) {
	handler := setupTestServer(t)

	// Guest programmatic traffic reaches the public handler without an internal
	// signature. A bad media request proves it was not rejected by auth first.
	guest := httptest.NewRequest(http.MethodPost, "/v1/extract", bytes.NewBufferString(`{"url":""}`))
	guest.Header.Set("Content-Type", "application/json")
	guestRec := httptest.NewRecorder()
	handler.ServeHTTP(guestRec, guest)
	assert.Equal(t, http.StatusBadRequest, guestRec.Code)

	// Programmatic API key traffic reaches the public handler without
	// internal headers. With an API key present, the canonical billing
	// middleware validates (or rejects) it but does not require HMAC.
	programmatic := httptest.NewRequest(http.MethodPost, "/v1/extract", bytes.NewBufferString(`{"url":""}`))
	programmatic.Header.Set("Content-Type", "application/json")
	programmatic.Header.Set("X-User-API-Key", "any-api-key")
	programmaticRec := httptest.NewRecorder()
	handler.ServeHTTP(programmaticRec, programmatic)
	// The canonical billing middleware must reject an unknown API key
	// with 401, proving auth middleware ran without requiring HMAC headers.
	assert.Equal(t, http.StatusUnauthorized, programmaticRec.Code)
}

func TestIngressContracts_UnsignedNuxtRoutesAreRejected(t *testing.T) {
	handler := setupTestServer(t)
	for _, test := range []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "web", method: http.MethodPost, path: "/v1/web/extract", body: `{"url":""}`},
		{name: "operator", method: http.MethodGet, path: "/v1/internal/operator/runtime/tasks"},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(test.method, test.path, bytes.NewBufferString(test.body))
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusUnauthorized, rec.Code)
			assert.Contains(t, rec.Body.String(), `"message":"unauthorized"`)
		})
	}
}

// TestPublicRouteMigration_OldAPIV1PathsRejected verifies that the old public
// /api/v1/* routes (now at /v1/*) return 404, proving no aliases were left.
func TestPublicRouteMigration_OldAPIV1PathsRejected(t *testing.T) {
	handler := setupTestServer(t)
	for _, path := range []string{
		"/api/v1/extract",
		"/api/v1/download",
		"/api/v1/download/task",
		"/api/v1/download/task/file",
		"/api/v1/merge",
		"/api/v1/convert",
		"/api/v1/openapi.json",
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusNotFound, rec.Code,
				"old public path %s must return 404 — route migrated to /v1/*", path)
		})
	}
	// Verify internal HMAC routes still live at /v1/web/* and /api/v1/internal/operator/*
	for _, path := range []string{
		"/v1/web/extract",
		"/v1/internal/operator/runtime/tasks",
	} {
		t.Run(path+"(hmac)", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusUnauthorized, rec.Code,
				"HMAC route %s must still reach middleware (401 not 404)", path)
		})
	}
	// Verify new /v1/ routes are reachable (bad request proves not 404)
	req := httptest.NewRequest(http.MethodPost, "/v1/extract", bytes.NewBufferString(`{"url":""}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code,
		"new /v1/extract must reach public handler (400 not 404)")
}
