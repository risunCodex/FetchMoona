package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"fetchmoona/internal/accounts"
)

// fakeAccountBillingStore is a stub for accountBillingStore used by the
// PublicIdentity / resolvePublicAPIKey tests. Only ResolveAPIKey is exercised
// by these tests; the other interface methods panic if called so unintended
// usage is loud and obvious.
type fakeAccountBillingStore struct {
	resolve func(context.Context, string) (accounts.ResolvedAPIKey, error)
	calls   []string
}

func (f *fakeAccountBillingStore) ResolveAPIKey(ctx context.Context, key string) (accounts.ResolvedAPIKey, error) {
	f.calls = append(f.calls, key)
	if f.resolve == nil {
		return accounts.ResolvedAPIKey{}, accounts.ErrInvalidAPIKey
	}
	return f.resolve(ctx, key)
}

func (f *fakeAccountBillingStore) Consume(context.Context, accounts.ConsumeInput) (accounts.ConsumeResult, error) {
	panic("fakeAccountBillingStore.Consume: unexpected call")
}

func (f *fakeAccountBillingStore) ConsumeGuest(context.Context, accounts.GuestConsumeInput) (accounts.GuestConsumeResult, error) {
	panic("fakeAccountBillingStore.ConsumeGuest: unexpected call")
}

func (f *fakeAccountBillingStore) ConsumeAndWriteUsage(context.Context, accounts.ConsumeInput, accounts.UsageEvent) (accounts.ConsumeResult, error) {
	panic("fakeAccountBillingStore.ConsumeAndWriteUsage: unexpected call")
}

func (f *fakeAccountBillingStore) WriteUsageEvent(context.Context, accounts.UsageEvent) error {
	panic("fakeAccountBillingStore.WriteUsageEvent: unexpected call")
}

// newPublicIdentityHandler wires PublicIdentity in front of a recorder that
// marks whether next.ServeHTTP was reached, so tests can distinguish
// "middleware rejected" from "middleware passed through".
func newPublicIdentityHandler(t *testing.T, store accountBillingStore) (http.Handler, *bool) {
	t.Helper()
	called := false
	rec := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		attribution, ok := accountAttributionFromContext(r.Context())
		_ = attribution
		_ = ok
		w.WriteHeader(http.StatusOK)
	})
	billing := newAccountBilling(store, testLogger(), "test-pepper")
	return billing.PublicIdentity()(rec), &called
}

// decodeErrorEnvelope decodes the Response envelope produced by WriteError.
func decodeErrorEnvelope(t *testing.T, rec *httptest.ResponseRecorder) Response {
	t.Helper()
	var env Response
	if err := json.NewDecoder(rec.Body).Decode(&env); err != nil {
		t.Fatalf("decode error envelope: %v", err)
	}
	return env
}

// --- PublicIdentity tests ----------------------------------------------------

func TestPublicIdentity_MissingHeader_Returns401Unauthorized(t *testing.T) {
	store := &fakeAccountBillingStore{}
	handler, nextCalled := newPublicIdentityHandler(t, store)

	req := httptest.NewRequest(http.MethodPost, "/v1/extract", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	env := decodeErrorEnvelope(t, rec)
	if env.OK {
		t.Fatalf("envelope.OK = true, want false")
	}
	if env.Error != "unauthorized" {
		t.Fatalf("envelope.Error = %q, want %q", env.Error, "unauthorized")
	}
	if env.Message == "" {
		t.Fatalf("envelope.Message is empty, want non-empty")
	}
	if *nextCalled {
		t.Fatalf("next handler was called; want rejection")
	}
	if len(store.calls) != 0 {
		t.Fatalf("ResolveAPIKey called %d times, want 0 when header is missing", len(store.calls))
	}
}

func TestPublicIdentity_EmptyHeader_Returns401Unauthorized(t *testing.T) {
	store := &fakeAccountBillingStore{}
	handler, nextCalled := newPublicIdentityHandler(t, store)

	req := httptest.NewRequest(http.MethodPost, "/v1/extract", nil)
	req.Header.Set("X-User-API-Key", "")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	env := decodeErrorEnvelope(t, rec)
	if env.Error != "unauthorized" {
		t.Fatalf("envelope.Error = %q, want %q", env.Error, "unauthorized")
	}
	if *nextCalled {
		t.Fatalf("next handler was called; want rejection")
	}
	if len(store.calls) != 0 {
		t.Fatalf("ResolveAPIKey called %d times, want 0 for empty header", len(store.calls))
	}
}

func TestPublicIdentity_WhitespaceHeader_Returns401Unauthorized(t *testing.T) {
	store := &fakeAccountBillingStore{}
	handler, nextCalled := newPublicIdentityHandler(t, store)

	req := httptest.NewRequest(http.MethodPost, "/v1/extract", nil)
	req.Header.Set("X-User-API-Key", "   \t  ")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	env := decodeErrorEnvelope(t, rec)
	if env.Error != "unauthorized" {
		t.Fatalf("envelope.Error = %q, want %q", env.Error, "unauthorized")
	}
	if *nextCalled {
		t.Fatalf("next handler was called; want rejection")
	}
	if len(store.calls) != 0 {
		t.Fatalf("ResolveAPIKey called %d times, want 0 for whitespace header", len(store.calls))
	}
}

func TestPublicIdentity_MultipleHeaderValues_Returns401Unauthorized(t *testing.T) {
	store := &fakeAccountBillingStore{}
	handler, nextCalled := newPublicIdentityHandler(t, store)

	req := httptest.NewRequest(http.MethodPost, "/v1/extract", nil)
	req.Header.Add("X-User-API-Key", "key-one")
	req.Header.Add("X-User-API-Key", "key-two")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	env := decodeErrorEnvelope(t, rec)
	if env.Error != "unauthorized" {
		t.Fatalf("envelope.Error = %q, want %q", env.Error, "unauthorized")
	}
	if *nextCalled {
		t.Fatalf("next handler was called; want rejection")
	}
	if len(store.calls) != 0 {
		t.Fatalf("ResolveAPIKey called %d times, want 0 when multiple headers are present", len(store.calls))
	}
}

func TestPublicIdentity_InvalidKey_Returns401Unauthorized(t *testing.T) {
	store := &fakeAccountBillingStore{
		resolve: func(ctx context.Context, key string) (accounts.ResolvedAPIKey, error) {
			return accounts.ResolvedAPIKey{}, accounts.ErrInvalidAPIKey
		},
	}
	handler, nextCalled := newPublicIdentityHandler(t, store)

	req := httptest.NewRequest(http.MethodPost, "/v1/extract", nil)
	req.Header.Set("X-User-API-Key", "key-definitely-not-valid")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	env := decodeErrorEnvelope(t, rec)
	if env.Error != "unauthorized" {
		t.Fatalf("envelope.Error = %q, want %q", env.Error, "unauthorized")
	}
	if *nextCalled {
		t.Fatalf("next handler was called; want rejection")
	}
	if len(store.calls) != 1 || store.calls[0] != "key-definitely-not-valid" {
		t.Fatalf("ResolveAPIKey calls = %v, want exactly one call with the provided key", store.calls)
	}
}

func TestPublicIdentity_RevokedKey_Returns401Unauthorized(t *testing.T) {
	store := &fakeAccountBillingStore{
		resolve: func(ctx context.Context, key string) (accounts.ResolvedAPIKey, error) {
			return accounts.ResolvedAPIKey{}, accounts.ErrAPIKeyRevoked
		},
	}
	handler, nextCalled := newPublicIdentityHandler(t, store)

	req := httptest.NewRequest(http.MethodPost, "/v1/extract", nil)
	req.Header.Set("X-User-API-Key", "revoked-key")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	env := decodeErrorEnvelope(t, rec)
	if env.Error != "unauthorized" {
		t.Fatalf("envelope.Error = %q, want %q", env.Error, "unauthorized")
	}
	if *nextCalled {
		t.Fatalf("next handler was called; want rejection")
	}
}

func TestPublicIdentity_StoreUnavailable_Returns503(t *testing.T) {
	// Sanity check: an unknown backend error (not a typed accounts.Err*) must
	// not pass the middleware through, and must not surface as 401. This is
	// the existing behavior we deliberately preserve.
	store := &fakeAccountBillingStore{
		resolve: func(ctx context.Context, key string) (accounts.ResolvedAPIKey, error) {
			return accounts.ResolvedAPIKey{}, errors.New("database is down")
		},
	}
	handler, nextCalled := newPublicIdentityHandler(t, store)

	req := httptest.NewRequest(http.MethodPost, "/v1/extract", nil)
	req.Header.Set("X-User-API-Key", "any-key")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
	if *nextCalled {
		t.Fatalf("next handler was called; want rejection")
	}
}

func TestPublicIdentity_ValidKey_PassesThrough(t *testing.T) {
	store := &fakeAccountBillingStore{
		resolve: func(ctx context.Context, key string) (accounts.ResolvedAPIKey, error) {
			if key == "valid-key" {
				return accounts.ResolvedAPIKey{
					APIKey: accounts.APIKey{ID: "apikey-1", UserID: "user-1", Name: "test"},
					User:   accounts.User{ID: "user-1", Email: "u@example.com"},
				}, nil
			}
			return accounts.ResolvedAPIKey{}, accounts.ErrInvalidAPIKey
		},
	}
	handler, nextCalled := newPublicIdentityHandler(t, store)

	req := httptest.NewRequest(http.MethodPost, "/v1/extract", nil)
	req.Header.Set("X-User-API-Key", "valid-key")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if !*nextCalled {
		t.Fatalf("next handler was not called; want pass-through")
	}
	if len(store.calls) != 1 || store.calls[0] != "valid-key" {
		t.Fatalf("ResolveAPIKey calls = %v, want exactly one call with the valid key", store.calls)
	}
}
