package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"fetchmoona/internal/accounts"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newCanonicalBillingHandler(store accounts.Repository, log *slog.Logger) *accountBilling {
	return newAccountBilling(store, log, "test-pepper")
}

func withTestAccountAttribution(ctx context.Context, accountID string) context.Context {
	return withAccountAttribution(ctx, accountAttribution{accountID: accountID})
}

// ---- Canonical account key CRUD tests ----

func TestCanonicalAccountKeyCreate(t *testing.T) {
	store := &testAccountStore{
		createKey: accounts.CreatedAPIKey{
			APIKey: accounts.APIKey{
				ID:   uuid.NewString(),
				Name: "Test Key",
			},
			RawKey: "test-raw-key-abc123",
		},
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := newAccountKeysHandler(store, log)

	body := `{"name":"Test Key"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/web/account/keys", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	ctx := context.WithValue(req.Context(), internalChannelKey, "web")
	ctx = context.WithValue(ctx, internalAccountIDKey, "test-account-id")
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	wrapped := TrustedWebAccount()(TimedHandler(handler.create))
	wrapped.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		OK   bool `json:"ok"`
		Data struct {
			KeyID  string `json:"keyId"`
			APIKey string `json:"apiKey"`
			Name   string `json:"name"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.True(t, resp.OK)
	assert.NotEmpty(t, resp.Data.KeyID)
	assert.Equal(t, "test-raw-key-abc123", resp.Data.APIKey)
	assert.Equal(t, "Test Key", resp.Data.Name)
}

func TestCanonicalAccountKeyList(t *testing.T) {
	keyID := uuid.NewString()
	store := &testAccountStore{
		keys: []accounts.APIKey{
			{ID: keyID, Name: "My Key"},
		},
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := newAccountKeysHandler(store, log)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/account/keys", nil)
	ctx := context.WithValue(req.Context(), internalChannelKey, "web")
	ctx = context.WithValue(ctx, internalAccountIDKey, "test-account-id")
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	wrapped := TrustedWebAccount()(TimedHandler(handler.list))
	wrapped.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		OK   bool `json:"ok"`
		Data struct {
			Keys []struct {
				ID      string `json:"id"`
				Name    string `json:"name"`
				Revoked bool   `json:"revoked"`
			} `json:"keys"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.True(t, resp.OK)
	require.Len(t, resp.Data.Keys, 1)
	assert.Equal(t, keyID, resp.Data.Keys[0].ID)
	assert.Equal(t, "My Key", resp.Data.Keys[0].Name)
	assert.False(t, resp.Data.Keys[0].Revoked)
}

func TestCanonicalAccountKeyRevoke(t *testing.T) {
	store := &testAccountStore{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := newAccountKeysHandler(store, log)

	keyID := uuid.NewString()
	mux := http.NewServeMux()
	mux.Handle("DELETE /api/v1/web/account/keys/{id}", TrustedWebAccount()(TimedHandler(handler.revoke)))

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/web/account/keys/"+keyID, nil)
	ctx := context.WithValue(req.Context(), internalChannelKey, "web")
	ctx = context.WithValue(ctx, internalAccountIDKey, "test-account-id")
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		OK   bool `json:"ok"`
		Data struct {
			Status string `json:"status"`
			KeyID  string `json:"keyId"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.True(t, resp.OK)
	assert.Equal(t, "revoked", resp.Data.Status)
	assert.Equal(t, keyID, resp.Data.KeyID)
}

func TestCanonicalAccountKeyCreateWithoutAttributionRejected(t *testing.T) {
	store := &testAccountStore{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := newAccountKeysHandler(store, log)

	body := `{"name":"Test Key"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/web/account/keys", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	wrapped := TrustedWebAccount()(TimedHandler(handler.create))
	wrapped.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

// ---- Canonical usage/activity tests ----

func TestCanonicalAccountUsage(t *testing.T) {
	store := &testAccountStore{
		usage: accounts.DailyUsage{
			TotalUsed:    5,
			WebUsed:      2,
			APIUsed:      2,
			TelegramUsed: 1,
			Remaining:    20,
			ResetAt:      testTime("2026-07-15T00:00:00Z"),
		},
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := newWebAccountHandler(store, log)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/account/usage", nil)
	ctx := context.WithValue(req.Context(), internalChannelKey, "web")
	ctx = context.WithValue(ctx, internalAccountIDKey, "test-account-id")
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	wrapped := TrustedWebAccount()(TimedHandler(handler.usage))
	wrapped.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		OK   bool `json:"ok"`
		Data struct {
			Plan  string `json:"plan"`
			Daily struct {
				Used         int `json:"used"`
				Limit        int `json:"limit"`
				WebUsed      int `json:"webUsed"`
				APIUsed      int `json:"apiUsed"`
				TelegramUsed int `json:"telegramUsed"`
			} `json:"daily"`
			ResetAt string `json:"resetAt"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.True(t, resp.OK)
	assert.Equal(t, 5, resp.Data.Daily.Used)
	assert.Equal(t, 2, resp.Data.Daily.WebUsed)
	assert.Equal(t, 2, resp.Data.Daily.APIUsed)
	assert.Equal(t, 1, resp.Data.Daily.TelegramUsed)
}

func TestCanonicalAccountActivity(t *testing.T) {
	store := &testAccountStore{
		activity: accounts.UsageEventPage{
			Events: []accounts.UsageEventRecord{
				{
					ID:         "evt-1",
					OccurredAt: testTime("2026-07-14T10:00:00Z"),
					Channel:    "web",
					Operation:  "extract",
					Outcome:    "allowed",
				},
				{
					ID:         "evt-2",
					OccurredAt: testTime("2026-07-14T10:05:00Z"),
					Channel:    "api",
					Operation:  "download",
					Outcome:    "allowed",
				},
			},
			Page:    1,
			PerPage: 20,
			Total:   2,
			HasMore: false,
		},
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := newWebAccountHandler(store, log)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/account/activity?page=1&perPage=20", nil)
	ctx := context.WithValue(req.Context(), internalChannelKey, "web")
	ctx = context.WithValue(ctx, internalAccountIDKey, "test-account-id")
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	wrapped := TrustedWebAccount()(TimedHandler(handler.activity))
	wrapped.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)

	var resp struct {
		OK   bool `json:"ok"`
		Data struct {
			Events []struct {
				ID        string `json:"id"`
				Channel   string `json:"channel"`
				Operation string `json:"operation"`
				Outcome   string `json:"outcome"`
			} `json:"events"`
			Page    int  `json:"page"`
			PerPage int  `json:"perPage"`
			Total   int  `json:"total"`
			HasMore bool `json:"hasMore"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	assert.True(t, resp.OK)
	require.Len(t, resp.Data.Events, 2)
	assert.Equal(t, "evt-1", resp.Data.Events[0].ID)
	assert.Equal(t, "web", string(resp.Data.Events[0].Channel))
	assert.Equal(t, "extract", resp.Data.Events[0].Operation)
	assert.Equal(t, "allowed", string(resp.Data.Events[0].Outcome))
	assert.Equal(t, 1, resp.Data.Page)
	assert.Equal(t, 20, resp.Data.PerPage)
	assert.Equal(t, 2, resp.Data.Total)
	assert.False(t, resp.Data.HasMore)
}

// ---- Legacy path unreachability tests ----

func TestLegacyConsoleRoutesAreUnreachable(t *testing.T) {
	// The active API must not carry a dormant JSON Console authority. Every
	// retained operator read is served by /api/v1/internal/operator/runtime/*.
	handler := setupTestServer(t)
	for _, path := range []string{
		"/api/v1/console/metrics",
		"/api/v1/console/platforms",
		"/api/v1/console/settings",
		"/api/v1/console/keys",
		"/api/v1/console/activity",
		"/api/v1/console/usage",
		"/api/v1/console/telegram",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		assert.Equalf(t, http.StatusNotFound, rec.Code,
			"legacy Console route %s must return 404", path)
	}
}

func TestLegacyAuthRegisterAndQuotaNotRegistered(t *testing.T) {
	store := &testAccountStore{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	billing := newCanonicalBillingHandler(store, log)
	accountKeysH := newAccountKeysHandler(store, log)

	rootMux := http.NewServeMux()
	rootMux.Handle("POST /api/v1/auth/keys", billing.PublicIdentity()(TimedHandler(accountKeysH.create)))
	rootMux.Handle("GET /api/v1/auth/keys", billing.PublicIdentity()(TimedHandler(accountKeysH.list)))
	rootMux.Handle("DELETE /api/v1/auth/keys/{id}", billing.PublicIdentity()(TimedHandler(accountKeysH.revoke)))

	// Legacy JSON-backed /api/v1/auth/register must not be registered.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", nil)
	rec := httptest.NewRecorder()
	rootMux.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code,
		"legacy /api/v1/auth/register must return 404")

	// Legacy JSON-backed /api/v1/auth/quota must not be registered.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/quota", nil)
	rec = httptest.NewRecorder()
	rootMux.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code,
		"legacy /api/v1/auth/quota must return 404")
}

func TestOpenAPIExposesOnlyActivePublicContract(t *testing.T) {
	spec := GenerateOpenAPISpec()
	paths, ok := spec["paths"].(map[string]interface{})
	require.True(t, ok)

	assert.Contains(t, paths, "/api/v1/extract")
	assert.Contains(t, paths, "/api/v1/auth/keys")
	assert.NotContains(t, paths, "/api/v1/auth/quota")
	assert.NotContains(t, paths, "/api/v1/web/extract")
	assert.NotContains(t, paths, "/api/v1/internal/operator/runtime/tasks")

	info, ok := spec["info"].(map[string]interface{})
	require.True(t, ok)
	description, ok := info["description"].(string)
	require.True(t, ok)
	assert.Contains(t, description, "20 usage units")
	assert.Contains(t, description, "extract = 1, download = 1, and merge = 0")
	assert.Contains(t, description, "validated cached extract response costs 0")
}

func TestCanonicalRootAuthKeysRequiresAuthentication(t *testing.T) {
	store := &testAccountStore{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	billing := newCanonicalBillingHandler(store, log)
	accountKeysH := newAccountKeysHandler(store, log)

	rootMux := http.NewServeMux()
	rootMux.Handle("GET /api/v1/auth/keys", billing.PublicIdentity()(TimedHandler(accountKeysH.list)))

	// No API key header — billing.PublicIdentity must return 401.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/keys", nil)
	rec := httptest.NewRecorder()
	rootMux.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code,
		"canonical /api/v1/auth/keys must require authentication")

	// Invalid API key — canonical store reject must return 401.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/keys", nil)
	req.Header.Set("X-User-API-Key", "invalid-key")
	rec = httptest.NewRecorder()
	rootMux.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code,
		"invalid API key must be rejected by canonical billing")
}
