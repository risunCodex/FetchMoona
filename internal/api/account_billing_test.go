package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"fetchmoona/internal/accounts"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeAccountBillingStore struct {
	resolved      accounts.ResolvedAPIKey
	resolveErr    error
	consumeErr    error
	consumeResult accounts.ConsumeResult
	guestErr      error
	guestResult   accounts.GuestConsumeResult
	consumes      []accounts.ConsumeInput
	guestConsumes []accounts.GuestConsumeInput
	events        []accounts.UsageEvent
}

func (s *fakeAccountBillingStore) ResolveAPIKey(_ context.Context, _ string) (accounts.ResolvedAPIKey, error) {
	return s.resolved, s.resolveErr
}

func (s *fakeAccountBillingStore) Consume(_ context.Context, input accounts.ConsumeInput) (accounts.ConsumeResult, error) {
	s.consumes = append(s.consumes, input)
	return accounts.ConsumeResult{Allowed: s.consumeErr == nil}, s.consumeErr
}

func (s *fakeAccountBillingStore) ConsumeGuest(_ context.Context, input accounts.GuestConsumeInput) (accounts.GuestConsumeResult, error) {
	s.guestConsumes = append(s.guestConsumes, input)
	if s.guestResult.Limit == 0 && s.guestErr == nil {
		used := len(s.guestConsumes) - 1
		if used >= 20 {
			return accounts.GuestConsumeResult{Plan: "guest", Used: used, Limit: 20}, accounts.ErrQuotaExceeded
		}
		return accounts.GuestConsumeResult{Allowed: true, Plan: "guest", Used: used + 1, Limit: 20}, nil
	}
	return s.guestResult, s.guestErr
}

func (s *fakeAccountBillingStore) ConsumeAndWriteUsage(_ context.Context, input accounts.ConsumeInput, event accounts.UsageEvent) (accounts.ConsumeResult, error) {
	s.consumes = append(s.consumes, input)
	if s.consumeErr != nil {
		return s.consumeResult, s.consumeErr
	}
	s.events = append(s.events, event)
	result := s.consumeResult
	result.Allowed = true
	return result, nil
}

func (s *fakeAccountBillingStore) WriteUsageEvent(_ context.Context, event accounts.UsageEvent) error {
	s.events = append(s.events, event)
	return nil
}

func testAccountBilling(t *testing.T, store *fakeAccountBillingStore) *accountBilling {
	t.Helper()
	return newAccountBilling(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "test-pepper")
}

func TestAccountBilling_PublicSuppliedInvalidKeyHasNoGuestFallback(t *testing.T) {
	store := &fakeAccountBillingStore{resolveErr: accounts.ErrInvalidAPIKey}
	billing := testAccountBilling(t, store)
	handler := billing.PublicIdentity()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/download/task", nil)
	req.Header.Set("X-User-API-Key", "invalid")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Empty(t, store.consumes)
}

func TestAccountBilling_GuestTwentyUsesAllowedTwentyFirstDenied(t *testing.T) {
	store := &fakeAccountBillingStore{}
	billing := testAccountBilling(t, store)
	called := 0
	handler := billing.PublicBill("download", func(*http.Request) bool { return true })(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called++
		w.WriteHeader(http.StatusNoContent)
	}))

	for i := range 21 {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/download", nil)
		req.RemoteAddr = "203.0.113.10:1234"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if i < 20 {
			assert.Equal(t, http.StatusNoContent, rec.Code)
		} else {
			assert.Equal(t, http.StatusTooManyRequests, rec.Code)
			assert.Contains(t, rec.Body.String(), `"error":"quota_exhausted"`)
			assert.Contains(t, rec.Body.String(), `"plan":"guest"`)
			assert.Contains(t, rec.Body.String(), `"used":20`)
			assert.Contains(t, rec.Body.String(), `"limit":20`)
		}
	}
	assert.Equal(t, 20, called)
	require.Len(t, store.guestConsumes, 21)
	for _, consumed := range store.guestConsumes {
		assert.Equal(t, accounts.ChannelAPI, consumed.Channel)
		assert.Equal(t, "download", consumed.Operation)
		assert.Len(t, consumed.IdentityHash, 64)
	}
}

func TestAccountBilling_MergeConsumesZero(t *testing.T) {
	accountID := uuid.NewString()
	store := &fakeAccountBillingStore{resolved: accounts.ResolvedAPIKey{
		APIKey: accounts.APIKey{ID: uuid.NewString(), AccountID: accountID}, Account: accounts.Account{ID: accountID},
	}}
	billing := testAccountBilling(t, store)
	handler := billing.PublicBill("merge", func(*http.Request) bool { return true })(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/merge", nil)
	req.Header.Set("X-User-API-Key", "valid")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)
	require.Len(t, store.events, 1)
	assert.Equal(t, 0, store.events[0].Cost)
	assert.Equal(t, "merge", store.consumes[0].Operation)
}

func TestAccountBilling_PublicHeadersCannotForgeWebAccountAttribution(t *testing.T) {
	store := &fakeAccountBillingStore{}
	billing := testAccountBilling(t, store)
	handler := billing.PublicIdentity()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attribution, ok := accountAttributionFromContext(r.Context())
		require.True(t, ok)
		assert.Empty(t, attribution.accountID)
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/download/task", nil)
	req.Header.Set("X-DA-Channel", "web")
	req.Header.Set("X-DA-Account-ID", uuid.NewString())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusNoContent, rec.Code)
	assert.Empty(t, store.consumes)
}

func TestAccountBilling_ChargesCanonicalAPIQuotaBeforeOperation(t *testing.T) {
	accountID := uuid.NewString()
	keyID := uuid.NewString()
	store := &fakeAccountBillingStore{resolved: accounts.ResolvedAPIKey{
		APIKey:  accounts.APIKey{ID: keyID, AccountID: accountID},
		Account: accounts.Account{ID: accountID},
	}}
	billing := testAccountBilling(t, store)
	called := false
	handler := billing.PublicBill("extract", func(*http.Request) bool { return true })(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", nil)
	req.Header.Set("X-User-API-Key", "valid")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	require.True(t, called)
	require.Len(t, store.consumes, 1)
	assert.Equal(t, accounts.ConsumeInput{AccountID: accountID, Channel: accounts.ChannelAPI, Operation: "extract"}, store.consumes[0])
	require.Len(t, store.events, 1)
	assert.Equal(t, accounts.UsageAllowed, store.events[0].Outcome)
	assert.Equal(t, keyID, store.events[0].APIKeyID)
}

func TestAccountBilling_OperationCostsMatchPolicy(t *testing.T) {
	tests := map[string]struct {
		operation string
		cost      int
		expected  bool
	}{
		"extract":  {operation: "extract", cost: 1, expected: true},
		"download": {operation: "download", cost: 1, expected: true},
		"merge":    {operation: "merge", cost: 0, expected: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			cost, err := accounts.CostForOperation(tc.operation)
			require.NoError(t, err)
			assert.Equal(t, tc.cost, cost)

			accountID := uuid.NewString()
			store := &fakeAccountBillingStore{resolved: accounts.ResolvedAPIKey{
				APIKey: accounts.APIKey{ID: uuid.NewString(), AccountID: accountID}, Account: accounts.Account{ID: accountID},
			}}
			billing := testAccountBilling(t, store)
			handler := billing.PublicBill(tc.operation, func(*http.Request) bool { return true })(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequest(http.MethodPost, "/api/v1/"+tc.operation, nil)
			req.Header.Set("X-User-API-Key", "valid")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusNoContent, rec.Code)
			require.Len(t, store.events, 1)
			assert.Equal(t, tc.cost, store.events[0].Cost)
			assert.Equal(t, tc.operation, store.events[0].Operation)
		})
	}
}

func TestAccountBilling_InvalidOperationRejected(t *testing.T) {
	_, err := accounts.CostForOperation("thumbnail")
	assert.ErrorIs(t, err, accounts.ErrInvalidOperation)
	_, err = accounts.CostForOperation("unknown")
	assert.ErrorIs(t, err, accounts.ErrInvalidOperation)
}

func TestAccountBilling_InvalidRequestNotCharged(t *testing.T) {
	accountID := uuid.NewString()
	store := &fakeAccountBillingStore{resolved: accounts.ResolvedAPIKey{
		APIKey: accounts.APIKey{ID: uuid.NewString(), AccountID: accountID}, Account: accounts.Account{ID: accountID},
	}}
	billing := testAccountBilling(t, store)
	called := false
	handler := billing.PublicBill("extract", func(*http.Request) bool { return false })(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", nil)
	req.Header.Set("X-User-API-Key", "valid")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.True(t, called)
	assert.Empty(t, store.consumes, "invalid request must not be charged")
	assert.Empty(t, store.events, "invalid request must not record usage")
}

func TestAccountBilling_ValidBillableRequestUsesOnlyQuotaPolicy(t *testing.T) {
	accountID := uuid.NewString()
	store := &fakeAccountBillingStore{resolved: accounts.ResolvedAPIKey{
		APIKey: accounts.APIKey{ID: uuid.NewString(), AccountID: accountID}, Account: accounts.Account{ID: accountID},
	}}
	billing := testAccountBilling(t, store)
	called := false
	handler := billing.PublicBill("download", func(*http.Request) bool { return true })(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/download", nil)
	req.Header.Set("X-User-API-Key", "valid")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.True(t, called)
	require.Len(t, store.consumes, 1)
	assert.Equal(t, accounts.UsageAllowed, store.events[0].Outcome)
}

func TestAccountBilling_AccountModeFailsClosed(t *testing.T) {
	store := &fakeAccountBillingStore{resolveErr: errors.New("postgres: connection refused")}
	billing := testAccountBilling(t, store)
	handler := billing.PublicIdentity()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("operation must not run when account resolution fails")
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/download/task", nil)
	req.Header.Set("X-User-API-Key", "valid")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, rec.Body.String(), `account_unavailable`)
}

func TestAccountBilling_DeniedQuotaDoesNotRunOperation(t *testing.T) {
	accountID := uuid.NewString()
	store := &fakeAccountBillingStore{
		resolved:      accounts.ResolvedAPIKey{Account: accounts.Account{ID: accountID}},
		consumeErr:    accounts.ErrQuotaExceeded,
		consumeResult: accounts.ConsumeResult{Plan: "free", Used: 25, Limit: 25, ResetAt: time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC)},
	}
	billing := testAccountBilling(t, store)
	handler := billing.PublicBill("extract", func(*http.Request) bool { return true })(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("operation must not run after quota denial")
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", nil)
	req.Header.Set("X-User-API-Key", "valid")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Contains(t, rec.Body.String(), `"error":"quota_exhausted"`)
	assert.Contains(t, rec.Body.String(), `"plan":"free"`)
	assert.Contains(t, rec.Body.String(), `"used":25`)
	assert.Contains(t, rec.Body.String(), `"limit":25`)
	require.Len(t, store.consumes, 1)
	require.Len(t, store.events, 1)
	assert.Equal(t, accounts.UsageDenied, store.events[0].Outcome)
	assert.Equal(t, 0, store.events[0].Cost)
	assert.True(t, errors.Is(store.consumeErr, accounts.ErrQuotaExceeded))
}
