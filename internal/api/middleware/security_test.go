package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

type stubAPIKeyValidator struct {
	apiKeyID string
	userID   string
	err      error
}

type stubAPIKeyRequirement bool

func (s stubAPIKeyValidator) ValidateAPIKey(ctx context.Context, rawKey string) (string, string, error) {
	return s.apiKeyID, s.userID, s.err
}

func (s stubAPIKeyRequirement) APIKeyRequired(ctx context.Context) bool {
	return bool(s)
}

func TestRequireAPIKeyValidatorUnavailableUsesJSONEnvelope(t *testing.T) {
	handler := RequireAPIKey(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/extract", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("content-type = %q", got)
	}
	if code := authErrorCodeFromBody(t, rec.Body.Bytes()); code != "auth_api_key_validator_unavailable" {
		t.Fatalf("error code = %q, want %q", code, "auth_api_key_validator_unavailable")
	}
}

func TestRequireAPIKeyMissingHeaderUsesJSONEnvelope(t *testing.T) {
	handler := RequireAPIKey(stubAPIKeyValidator{apiKeyID: "k_1", userID: "u_1"})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/extract", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	if code := authErrorCodeFromBody(t, rec.Body.Bytes()); code != "auth_missing_api_key" {
		t.Fatalf("error code = %q, want %q", code, "auth_missing_api_key")
	}

	var payload struct {
		Success bool `json:"success"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}
	if payload.Success {
		t.Fatal("expected success=false")
	}
}

func TestRouteSecurityUsesDynamicAPIKeyRequirement(t *testing.T) {
	handler := RouteSecurity(RouteSecurityOptions{
		APIKeyRequirement: stubAPIKeyRequirement(true),
		APIKeyValidator:   stubAPIKeyValidator{apiKeyID: "k_1", userID: "u_1"},
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/extract", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
}

func TestRouteSecurityForceAPIKey(t *testing.T) {
	handler := RouteSecurity(RouteSecurityOptions{
		ForceAPIKey:     true,
		APIKeyValidator: stubAPIKeyValidator{apiKeyID: "k_1", userID: "u_1"},
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/extract", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
}
