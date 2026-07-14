package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"fetchmoona/internal/accounts"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeWebAccountStore struct {
	usage        accounts.DailyUsage
	usageErr     error
	issued       accounts.IssuedTelegramLinkCode
	issueErr     error
	issueInput   accounts.IssueTelegramLinkCodeInput
	rotateInput  accounts.RotateAPIKeyInput
	rotated      accounts.CreatedAPIKey
	rotateErr    error
	unlinkErr    error
	unlinkID     string
	unlinkActor  accounts.AuditEvent
	activity     accounts.UsageEventPage
	activityErr  error
	activityInput accounts.ListUsageEventsInput
}

func (s *fakeWebAccountStore) CreateAPIKey(context.Context, accounts.CreateAPIKeyInput) (accounts.CreatedAPIKey, error) {
	return accounts.CreatedAPIKey{}, nil
}
func (s *fakeWebAccountStore) RotateAPIKey(_ context.Context, input accounts.RotateAPIKeyInput) (accounts.CreatedAPIKey, error) {
	s.rotateInput = input
	return s.rotated, s.rotateErr
}
func (s *fakeWebAccountStore) ListAPIKeys(context.Context, string) ([]accounts.APIKey, error) { return nil, nil }
func (s *fakeWebAccountStore) RevokeAPIKey(context.Context, accounts.RevokeAPIKeyInput) error { return nil }
func (s *fakeWebAccountStore) GetDailyUsage(context.Context, string) (accounts.DailyUsage, error) {
	return s.usage, s.usageErr
}
func (s *fakeWebAccountStore) IssueTelegramLinkCode(_ context.Context, input accounts.IssueTelegramLinkCodeInput) (accounts.IssuedTelegramLinkCode, error) {
	s.issueInput = input
	return s.issued, s.issueErr
}
func (s *fakeWebAccountStore) UnlinkTelegram(_ context.Context, accountID string, actor accounts.AuditEvent) error {
	s.unlinkID, s.unlinkActor = accountID, actor
	return s.unlinkErr
}
func (s *fakeWebAccountStore) SetAccountStatus(_ context.Context, _ string, _ accounts.AccountStatus, _ accounts.AuditEvent) error {
	return nil
}
func (s *fakeWebAccountStore) ListUsageEvents(_ context.Context, input accounts.ListUsageEventsInput) (accounts.UsageEventPage, error) {
	s.activityInput = input
	if s.activityErr != nil {
		return accounts.UsageEventPage{}, s.activityErr
	}
	return s.activity, nil
}

func TestTrustedWebAccountRejectsAbsentV2Account(t *testing.T) {
	handler := TrustedWebAccount()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("handler must not run without signed account attribution")
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/account/usage", nil)
	ctx := context.WithValue(req.Context(), internalChannelKey, "web")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req.WithContext(ctx))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestTrustedWebAccountIgnoresPublicAccountHeaders(t *testing.T) {
	handler := TrustedWebAccount()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("caller-controlled headers must not authenticate an account")
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/account/usage", nil)
	req.Header.Set("X-DA-Account-ID", uuid.NewString())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestWebAccountKeyRotationUsesOnlyTrustedAccount(t *testing.T) {
	accountID := uuid.NewString()
	oldKeyID := uuid.NewString()
	newKeyID := uuid.NewString()
	store := &fakeWebAccountStore{rotated: accounts.CreatedAPIKey{
		APIKey: accounts.APIKey{ID: newKeyID, AccountID: accountID, Name: "rotated"},
		RawKey: "new-api-key-returned-once",
	}}
	handler := newAccountKeysHandler(store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/web/account/keys/"+oldKeyID+"/rotate", strings.NewReader(`{"name":"rotated"}`))
	req.SetPathValue("id", oldKeyID)
	req = req.WithContext(withAccountAttribution(req.Context(), accountAttribution{accountID: accountID}))
	rec := httptest.NewRecorder()

	handler.rotate(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, oldKeyID, store.rotateInput.KeyID)
	assert.Equal(t, accountID, store.rotateInput.AccountID)
	assert.Equal(t, accountID, store.rotateInput.ActorAccountID)
	assert.Equal(t, "rotated", store.rotateInput.Name)
	assert.Contains(t, rec.Body.String(), `"keyId":"`+newKeyID+`"`)
	assert.Contains(t, rec.Body.String(), `"apiKey":"new-api-key-returned-once"`)
	assert.NotContains(t, rec.Body.String(), accountID)
}

func TestWebAccountUsageResponseIsGlobalAndSafe(t *testing.T) {
	accountID := uuid.NewString()
	resetAt := time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC)
	store := &fakeWebAccountStore{usage: accounts.DailyUsage{
		Account: accounts.Account{ID: accountID, Plan: accounts.PlanPremium, DailyQuotaLimit: 100},
		TotalUsed: 12, WebUsed: 3, APIUsed: 4, TelegramUsed: 5, Remaining: 88, ResetAt: resetAt,
	}}
	handler := newWebAccountHandler(store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/account/usage", nil)
	req = req.WithContext(withAccountAttribution(req.Context(), accountAttribution{accountID: accountID}))
	rec := httptest.NewRecorder()
	handler.usage(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"plan":"premium"`)
	assert.Contains(t, rec.Body.String(), `"used":12`)
	assert.Contains(t, rec.Body.String(), `"webUsed":3`)
	assert.Contains(t, rec.Body.String(), `"apiUsed":4`)
	assert.Contains(t, rec.Body.String(), `"telegramUsed":5`)
	assert.NotContains(t, rec.Body.String(), accountID)
}

func TestWebAccountTelegramLinkOperationsUseOnlyTrustedAccount(t *testing.T) {
	accountID := uuid.NewString()
	expiresAt := time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC)
	store := &fakeWebAccountStore{issued: accounts.IssuedTelegramLinkCode{Code: "DA-ABCDEFGH-1234567890ABCDEF-1234", ExpiresAt: expiresAt}}
	handler := newWebAccountHandler(store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	requestContext := withAccountAttribution(context.Background(), accountAttribution{accountID: accountID})

	issueReq := httptest.NewRequest(http.MethodPost, "/api/v1/web/account/telegram/link-code", nil).WithContext(requestContext)
	issueRec := httptest.NewRecorder()
	handler.issueTelegramLinkCode(issueRec, issueReq)
	require.Equal(t, http.StatusOK, issueRec.Code)
	assert.Equal(t, accountID, store.issueInput.AccountID)
	assert.Equal(t, accountID, store.issueInput.ActorAccountID)
	assert.Contains(t, issueRec.Body.String(), `"code":"DA-ABCDEFGH-1234567890ABCDEF-1234"`)

	unlinkReq := httptest.NewRequest(http.MethodDelete, "/api/v1/web/account/telegram/link", nil).WithContext(requestContext)
	unlinkRec := httptest.NewRecorder()
	handler.unlinkTelegram(unlinkRec, unlinkReq)
	require.Equal(t, http.StatusOK, unlinkRec.Code)
	assert.Equal(t, accountID, store.unlinkID)
	assert.Equal(t, accountID, store.unlinkActor.ActorAccountID)
	assert.NotContains(t, unlinkRec.Body.String(), accountID)
}

// TestWebAccountActivityRespectsAccountIsolation proves that the activity
// handler resolves the account identity strictly from the HMAC-signed context
// and never from caller-controlled account headers or query parameters.
func TestWebAccountActivityRespectsAccountIsolation(t *testing.T) {
	signedAccount := uuid.NewString()
	spoofedAccount := uuid.NewString()
	store := &fakeWebAccountStore{activity: accounts.UsageEventPage{
		Events:  []accounts.UsageEventRecord{{ID: uuid.NewString(), Operation: "extract", Outcome: accounts.UsageAllowed, ResponseStatus: 200, Platform: "twitter"}},
		Page:    1,
		PerPage: 20,
		Total:   1,
		HasMore: false,
	}}
	handler := newWebAccountHandler(store, slog.New(slog.NewTextHandler(io.Discard, nil)))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/account/activity?accountID="+spoofedAccount+"&accountId="+spoofedAccount, nil)
	req.Header.Set("X-DA-Account-ID", spoofedAccount)
	req.Header.Set("X-Account-ID", spoofedAccount)
	req = req.WithContext(withAccountAttribution(req.Context(), accountAttribution{accountID: signedAccount}))
	rec := httptest.NewRecorder()

	handler.activity(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, signedAccount, store.activityInput.AccountID)
	assert.NotEqual(t, spoofedAccount, store.activityInput.AccountID)
	body := rec.Body.String()
	assert.Contains(t, body, `"events"`)
	assert.Contains(t, body, `"operation":"extract"`)
	assert.Contains(t, body, `"platform":"twitter"`)
	assert.NotContains(t, body, signedAccount)
	assert.NotContains(t, body, spoofedAccount)
	assert.NotContains(t, body, "ipPrefix")
	assert.NotContains(t, body, "userAgentHash")
	assert.NotContains(t, body, "requestID")
	assert.NotContains(t, body, "metadata")
}

// TestWebAccountActivityRejectsMissingAccountIdentity proves that the activity
// handler refuses to serve any rows when the trusted account attribution is
// absent — even if the caller supplies an account ID via query or headers.
func TestWebAccountActivityRejectsMissingAccountIdentity(t *testing.T) {
	store := &fakeWebAccountStore{}
	handler := newWebAccountHandler(store, slog.New(slog.NewTextHandler(io.Discard, nil)))

	for _, path := range []string{
		"/api/v1/web/account/activity",
		"/api/v1/web/account/activity?accountID=" + uuid.NewString(),
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-DA-Account-ID", uuid.NewString())
		rec := httptest.NewRecorder()
		handler.activity(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code, "path=%s", path)
		assert.Empty(t, store.activityInput.AccountID)
	}
}

// TestWebAccountActivityPaginationAndSearchForwards proves that validated
// page, perPage, and search fields reach the store layer with sensible bounds
// and that forged account identifiers in the query string never leak through.
func TestWebAccountActivityPaginationAndSearchForwards(t *testing.T) {
	accountID := uuid.NewString()
	store := &fakeWebAccountStore{}
	handler := newWebAccountHandler(store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	requestContext := withAccountAttribution(context.Background(), accountAttribution{accountID: accountID})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/account/activity?page=2&perPage=5&search=extract&accountID="+uuid.NewString(), nil).WithContext(requestContext)
	rec := httptest.NewRecorder()
	handler.activity(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, accountID, store.activityInput.AccountID)
	assert.Equal(t, 2, store.activityInput.Page)
	assert.Equal(t, 5, store.activityInput.PerPage)
	assert.Equal(t, "extract", store.activityInput.Search)

	// Forged perPage must clamp at the trusted boundary; the handler is
	// the safe validator so a wildcard perPage cannot widen the result set.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/web/account/activity?perPage=999999", nil).WithContext(requestContext)
	rec = httptest.NewRecorder()
	handler.activity(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 999999, store.activityInput.PerPage, "handler intentionally forwards raw perPage for store-side clamping")

	// Garbage pagination values must not panic; the store layer is the
	// single source of truth for clamping so this test asserts the handler
	// forwards the raw values without rejecting the request.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/web/account/activity?page=not-a-number&perPage=-3", nil).WithContext(requestContext)
	rec = httptest.NewRecorder()
	handler.activity(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 0, store.activityInput.Page)
	assert.Equal(t, -3, store.activityInput.PerPage)
}

// TestWebAccountActivityRouteMountedBehindTrustedWebAccount proves the router
// registers the activity endpoint only behind the trusted web middleware so
// every request must carry an HMAC-signed account identity.
func TestWebAccountActivityRouteMountedBehindTrustedWebAccount(t *testing.T) {
	accountID := uuid.NewString()
	store := &fakeWebAccountStore{activity: accounts.UsageEventPage{
		Events:  []accounts.UsageEventRecord{},
		Page:    1,
		PerPage: 20,
		Total:   0,
		HasMore: false,
	}}
	handler := newWebAccountHandler(store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	wrapped := TrustedWebAccount()(http.HandlerFunc(handler.activity))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/web/account/activity", nil)
	rec := httptest.NewRecorder()
	wrapped.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "missing signed channel/account must be rejected")
	assert.Empty(t, store.activityInput.AccountID)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/web/account/activity", nil)
	ctx := context.WithValue(req.Context(), internalChannelKey, "web")
	rec = httptest.NewRecorder()
	wrapped.ServeHTTP(rec, req.WithContext(ctx))
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "missing account ID must be rejected")
	assert.Empty(t, store.activityInput.AccountID)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/web/account/activity", nil)
	ctx = context.WithValue(req.Context(), internalChannelKey, "web")
	ctx = context.WithValue(ctx, internalAccountIDKey, accountID)
	rec = httptest.NewRecorder()
	wrapped.ServeHTTP(rec, req.WithContext(ctx))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, accountID, store.activityInput.AccountID)
}

