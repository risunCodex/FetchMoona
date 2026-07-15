package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fetchmoona/internal/accounts"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeWebAccountStore struct {
	usage         accounts.DailyUsage
	usageErr      error
	issued        accounts.IssuedTelegramLinkCode
	issueErr      error
	issueInput    accounts.IssueTelegramLinkCodeInput
	rotateInput   accounts.RotateAPIKeyInput
	rotated       accounts.CreatedAPIKey
	rotateErr     error
	unlinkErr     error
	unlinkID      string
	unlinkActor   accounts.AuditEvent
	activity      accounts.UsageEventPage
	activityErr   error
	activityInput accounts.ListUsageEventsInput
}

func (s *fakeWebAccountStore) GetUser(context.Context, string) (accounts.User, error) {
	return accounts.User{}, nil
}
func (s *fakeWebAccountStore) GetUserByEmail(context.Context, string) (accounts.User, error) {
	return accounts.User{}, nil
}
func (s *fakeWebAccountStore) GetUserByUsername(context.Context, string) (accounts.User, error) {
	return accounts.User{}, nil
}
func (s *fakeWebAccountStore) CreateUser(context.Context, string, string, string) (accounts.User, error) {
	return accounts.User{}, nil
}
func (s *fakeWebAccountStore) CreateAPIKey(context.Context, accounts.CreateAPIKeyInput) (accounts.CreatedAPIKey, error) {
	return accounts.CreatedAPIKey{}, nil
}
func (s *fakeWebAccountStore) RotateAPIKey(_ context.Context, input accounts.RotateAPIKeyInput) (accounts.CreatedAPIKey, error) {
	s.rotateInput = input
	return s.rotated, s.rotateErr
}
func (s *fakeWebAccountStore) ListAPIKeys(context.Context, string) ([]accounts.APIKey, error) {
	return nil, nil
}
func (s *fakeWebAccountStore) RevokeAPIKey(context.Context, accounts.RevokeAPIKeyInput) error {
	return nil
}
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
func (s *fakeWebAccountStore) GetUserByEmailOrUsername(context.Context, string) (accounts.User, error) {
	return accounts.User{}, nil
}
func (s *fakeWebAccountStore) CountUsers(context.Context) (int, error) { return 5, nil }
func (s *fakeWebAccountStore) UpdateProfile(_ context.Context, _ string, _ string, _ string, _ accounts.AuditEvent) error {
	return nil
}
func (s *fakeWebAccountStore) UpdatePassword(_ context.Context, _ string, _ string, _ accounts.AuditEvent) error {
	return nil
}
func (s *fakeWebAccountStore) SetUserStatus(_ context.Context, _ string, _ accounts.UserStatus, _ accounts.AuditEvent) error {
	return nil
}
func (s *fakeWebAccountStore) ListUsageEvents(_ context.Context, input accounts.ListUsageEventsInput) (accounts.UsageEventPage, error) {
	s.activityInput = input
	if s.activityErr != nil {
		return accounts.UsageEventPage{}, s.activityErr
	}
	return s.activity, nil
}
func (s *fakeWebAccountStore) WriteUsageEvent(context.Context, accounts.UsageEvent) error { return nil }
func (s *fakeWebAccountStore) WriteAuditEvent(context.Context, accounts.AuditEvent) error { return nil }
func (s *fakeWebAccountStore) Consume(context.Context, accounts.ConsumeInput) (accounts.ConsumeResult, error) {
	return accounts.ConsumeResult{}, nil
}
func (s *fakeWebAccountStore) ConsumeAndWriteUsage(context.Context, accounts.ConsumeInput, accounts.UsageEvent) (accounts.ConsumeResult, error) {
	return accounts.ConsumeResult{}, nil
}
func (s *fakeWebAccountStore) ConsumeGuest(context.Context, accounts.GuestConsumeInput) (accounts.GuestConsumeResult, error) {
	return accounts.GuestConsumeResult{}, nil
}
func (s *fakeWebAccountStore) ResolveAPIKey(context.Context, string) (accounts.ResolvedAPIKey, error) {
	return accounts.ResolvedAPIKey{}, nil
}
func (s *fakeWebAccountStore) ResolveTelegramIdentity(context.Context, int64) (accounts.TelegramIdentity, error) {
	return accounts.TelegramIdentity{}, nil
}
func (s *fakeWebAccountStore) ConsumeTelegram(context.Context, accounts.TelegramConsumeInput) (accounts.ConsumeResult, error) {
	return accounts.ConsumeResult{}, nil
}
func (s *fakeWebAccountStore) ConsumeTelegramLinkCode(context.Context, accounts.ConsumeTelegramLinkCodeInput) (accounts.TelegramIdentity, error) {
	return accounts.TelegramIdentity{}, nil
}
func (s *fakeWebAccountStore) UpsertTelegramIdentity(context.Context, accounts.TelegramIdentityInput) (accounts.TelegramIdentity, error) {
	return accounts.TelegramIdentity{}, nil
}

func TestTrustedWebAccountRejectsAbsentV2Account(t *testing.T) {
	handler := TrustedWebAccount()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("handler must not run without signed account attribution")
	}))
	req := httptest.NewRequest(http.MethodGet, "/v1/web/account/usage", nil)
	ctx := context.WithValue(req.Context(), internalChannelKey, "web")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req.WithContext(ctx))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestTrustedWebAccountIgnoresPublicAccountHeaders(t *testing.T) {
	handler := TrustedWebAccount()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("caller-controlled headers must not authenticate an account")
	}))
	req := httptest.NewRequest(http.MethodGet, "/v1/web/account/usage", nil)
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
		APIKey: accounts.APIKey{ID: newKeyID, UserID: accountID, Name: "rotated"},
		RawKey: "new-api-key-returned-once",
	}}
	handler := newAccountKeysHandler(store, slog.New(slog.NewTextHandler(io.Discard, nil)))
	req := httptest.NewRequest(http.MethodPost, "/v1/web/account/keys/"+oldKeyID+"/rotate", strings.NewReader(`{"name":"rotated"}`))
	req.SetPathValue("id", oldKeyID)
	ctx := context.WithValue(req.Context(), internalAccountIDKey, accountID)
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()

	handler.rotate(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotEmpty(t, store.rotateInput.KeyID)
	assert.Equal(t, accountID, store.rotateInput.UserID)
}
