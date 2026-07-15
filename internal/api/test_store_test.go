package api

import (
	"context"
	"time"

	"fetchmoona/internal/accounts"
)

// testAccountStore implements accounts.Repository with safe defaults for
// integration-style tests that need a full server but don't test billing paths.
type testAccountStore struct {
	createKey accounts.CreatedAPIKey
	keys      []accounts.APIKey
	usage     accounts.DailyUsage
	activity  accounts.UsageEventPage
}

func (s *testAccountStore) Consume(context.Context, accounts.ConsumeInput) (accounts.ConsumeResult, error) {
	return accounts.ConsumeResult{Allowed: true}, nil
}
func (s *testAccountStore) ConsumeAndWriteUsage(context.Context, accounts.ConsumeInput, accounts.UsageEvent) (accounts.ConsumeResult, error) {
	return accounts.ConsumeResult{Allowed: true}, nil
}
func (s *testAccountStore) ConsumeGuest(context.Context, accounts.GuestConsumeInput) (accounts.GuestConsumeResult, error) {
	return accounts.GuestConsumeResult{Allowed: true}, nil
}
func (s *testAccountStore) GetUser(context.Context, string) (accounts.User, error) {
	return accounts.User{}, nil
}
func (s *testAccountStore) GetUserByEmail(context.Context, string) (accounts.User, error) {
	return accounts.User{}, nil
}
func (s *testAccountStore) GetUserByUsername(context.Context, string) (accounts.User, error) {
	return accounts.User{}, nil
}
func (s *testAccountStore) CreateUser(context.Context, string, string, string) (accounts.User, error) {
	return accounts.User{}, nil
}
func (s *testAccountStore) CreateAPIKey(_ context.Context, _ accounts.CreateAPIKeyInput) (accounts.CreatedAPIKey, error) {
	return s.createKey, nil
}
func (s *testAccountStore) RotateAPIKey(_ context.Context, _ accounts.RotateAPIKeyInput) (accounts.CreatedAPIKey, error) {
	return s.createKey, nil
}
func (s *testAccountStore) ListAPIKeys(_ context.Context, _ string) ([]accounts.APIKey, error) {
	return s.keys, nil
}
func (s *testAccountStore) RevokeAPIKey(_ context.Context, _ accounts.RevokeAPIKeyInput) error {
	return nil
}
func (s *testAccountStore) ResolveAPIKey(_ context.Context, _ string) (accounts.ResolvedAPIKey, error) {
	return accounts.ResolvedAPIKey{}, accounts.ErrInvalidAPIKey
}
func (s *testAccountStore) GetDailyUsage(_ context.Context, _ string) (accounts.DailyUsage, error) {
	return s.usage, nil
}
func (s *testAccountStore) IssueTelegramLinkCode(_ context.Context, _ accounts.IssueTelegramLinkCodeInput) (accounts.IssuedTelegramLinkCode, error) {
	return accounts.IssuedTelegramLinkCode{}, nil
}
func (s *testAccountStore) UnlinkTelegram(_ context.Context, _ string, _ accounts.AuditEvent) error {
	return nil
}
func (s *testAccountStore) GetUserByEmailOrUsername(_ context.Context, _ string) (accounts.User, error) {
	return accounts.User{}, nil
}
func (s *testAccountStore) CountUsers(_ context.Context) (int, error) { return 5, nil }
func (s *testAccountStore) UpdateProfile(_ context.Context, _ string, _ string, _ string, _ accounts.AuditEvent) error {
	return nil
}
func (s *testAccountStore) UpdatePassword(_ context.Context, _ string, _ string, _ accounts.AuditEvent) error {
	return nil
}
func (s *testAccountStore) SetUserStatus(_ context.Context, _ string, _ accounts.UserStatus, _ accounts.AuditEvent) error {
	return nil
}
func (s *testAccountStore) WriteUsageEvent(_ context.Context, _ accounts.UsageEvent) error {
	return nil
}
func (s *testAccountStore) WriteAuditEvent(_ context.Context, _ accounts.AuditEvent) error {
	return nil
}
func (s *testAccountStore) UpsertTelegramIdentity(_ context.Context, _ accounts.TelegramIdentityInput) (accounts.TelegramIdentity, error) {
	return accounts.TelegramIdentity{}, nil
}
func (s *testAccountStore) ResolveTelegramIdentity(_ context.Context, _ int64) (accounts.TelegramIdentity, error) {
	return accounts.TelegramIdentity{}, nil
}
func (s *testAccountStore) ConsumeTelegram(_ context.Context, _ accounts.TelegramConsumeInput) (accounts.ConsumeResult, error) {
	return accounts.ConsumeResult{Allowed: true}, nil
}
func (s *testAccountStore) ConsumeTelegramLinkCode(_ context.Context, _ accounts.ConsumeTelegramLinkCodeInput) (accounts.TelegramIdentity, error) {
	return accounts.TelegramIdentity{}, nil
}
func (s *testAccountStore) ListUsageEvents(_ context.Context, _ accounts.ListUsageEventsInput) (accounts.UsageEventPage, error) {
	return s.activity, nil
}

// RuntimeTaskStore methods let full-router tests assert that the internal
// operator ingress reaches the HMAC-protected Nuxt mux.
func (s *testAccountStore) Started(context.Context, accounts.RuntimeTask) error { return nil }
func (s *testAccountStore) Transitioned(context.Context, accounts.RuntimeTask, accounts.TaskStatus) error {
	return nil
}
func (s *testAccountStore) Completed(context.Context, accounts.RuntimeTask) error { return nil }
func (s *testAccountStore) ListTasks(context.Context, accounts.ListRuntimeTasksInput) (accounts.RuntimeTaskPage, error) {
	return accounts.RuntimeTaskPage{}, nil
}
func (s *testAccountStore) ListEvents(context.Context, accounts.ListRuntimeEventsInput) (accounts.RuntimeEventPage, error) {
	return accounts.RuntimeEventPage{}, nil
}
func (s *testAccountStore) CleanupRetained(context.Context, time.Time) (int64, error) { return 0, nil }

func testTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}
