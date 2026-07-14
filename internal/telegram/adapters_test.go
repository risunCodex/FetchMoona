package telegram

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fetchmoona/internal/accounts"
	"fetchmoona/internal/download"
	"fetchmoona/internal/extract"
)

type fakeAccountStore struct {
	identity      accounts.TelegramIdentity
	account       accounts.Account
	consume       accounts.ConsumeResult
	err           error
	calls         int
	linkCodeIdentity accounts.TelegramIdentity
	linkCodeErr      error
	resolveIdentity  accounts.TelegramIdentity
	resolveErr       error
	usage            accounts.DailyUsage
	usageErr         error
	unlinkErr        error
}

func (s *fakeAccountStore) UpsertTelegramIdentity(context.Context, accounts.TelegramIdentityInput) (accounts.TelegramIdentity, error) {
	return s.identity, nil
}

func (s *fakeAccountStore) GetAccount(context.Context, string) (accounts.Account, error) {
	return s.account, nil
}

func (s *fakeAccountStore) ConsumeTelegram(context.Context, accounts.TelegramConsumeInput) (accounts.ConsumeResult, error) {
	s.calls++
	return s.consume, s.err
}

func (s *fakeAccountStore) ConsumeTelegramLinkCode(context.Context, accounts.ConsumeTelegramLinkCodeInput) (accounts.TelegramIdentity, error) {
	return s.linkCodeIdentity, s.linkCodeErr
}

func (s *fakeAccountStore) ResolveTelegramIdentity(context.Context, int64) (accounts.TelegramIdentity, error) {
	return s.resolveIdentity, s.resolveErr
}

func (s *fakeAccountStore) GetDailyUsage(context.Context, string) (accounts.DailyUsage, error) {
	return s.usage, s.usageErr
}

func (s *fakeAccountStore) UnlinkTelegram(context.Context, string, accounts.AuditEvent) error {
	return s.unlinkErr
}

type fakeRegistry struct {
	result *extract.Result
	err    error
	url    string
}

func (r *fakeRegistry) Extract(_ context.Context, url string) (*extract.Result, error) {
	r.url = url
	return r.result, r.err
}

type fakeDownloadEngine struct {
	id          string
	task        download.Task
	startURL    string
	startConfig download.Config
	resolved    string
	outputPath  string
}

func (e *fakeDownloadEngine) Start(_ context.Context, url string, cfg download.Config, _ string) (string, error) {
	e.startURL = url
	e.startConfig = cfg
	return e.id, nil
}

func (e *fakeDownloadEngine) GetTask(id string) (download.Task, bool) {
	return e.task, id == e.id
}

func (e *fakeDownloadEngine) ResolvePath(baseName string) string {
	e.resolved = baseName
	return e.outputPath
}

func TestAccountQuotaAdapterBoundsDevelopmentGuest(t *testing.T) {
	now := time.Date(2026, 7, 11, 12, 0, 0, 0, time.UTC)
	adapter := newAccountQuotaAdapter(nil, 1, func() time.Time { return now })
	actor := Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish}

	account, quota, err := adapter.ReserveLink(context.Background(), actor)
	if err != nil {
		t.Fatalf("reserve guest quota: %v", err)
	}
	if account.Plan != "guest" || quota.Remaining != 0 {
		t.Fatalf("unexpected first guest reservation: %#v %#v", account, quota)
	}
	_, quota, err = adapter.ReserveLink(context.Background(), actor)
	if !errors.Is(err, ErrQuotaExceeded) || quota.Remaining != 0 {
		t.Fatalf("guest overage = %#v, %v; want exhausted quota", quota, err)
	}
}

func TestAccountQuotaAdapterChargesLinkedIdentity(t *testing.T) {
	const accountID = "427fcece-4e41-401a-8f7c-4f8d89b2bf4f"
	store := &fakeAccountStore{
		identity: accounts.TelegramIdentity{TelegramID: 42, AccountID: accountID},
		account:  accounts.Account{ID: accountID, Plan: accounts.PlanPremium},
		consume:  accounts.ConsumeResult{Allowed: true, Remaining: 17, ResetAt: time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC)},
	}
	adapter := newAccountQuotaAdapter(store, 1, time.Now)
	account, quota, err := adapter.ReserveLink(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish})
	if err != nil {
		t.Fatalf("reserve linked quota: %v", err)
	}
	if store.calls != 1 || account.ID != accountID || account.Plan != string(accounts.PlanPremium) || quota.Remaining != 17 {
		t.Fatalf("linked account reservation = %#v %#v calls=%d", account, quota, store.calls)
	}
}

func TestMediaCoreAdapterUsesEngineResolvedOutputPath(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(output, []byte("media"), 0o600); err != nil {
		t.Fatalf("write output: %v", err)
	}
	registry := &fakeRegistry{result: &extract.Result{
		Title: "  Example\nClip  ",
		Media: []extract.MediaItem{{URL: "https://cdn.example.test/clip.mp4", Filename: "clip.mp4"}},
	}}
	engine := &fakeDownloadEngine{
		id:         "task-1",
		task:       download.Task{ID: "task-1", Status: download.StatusCompleted, OutputPath: "clip.mp4"},
		outputPath: output,
	}
	adapter, err := NewMediaCoreAdapter(registry, engine)
	if err != nil {
		t.Fatalf("new media adapter: %v", err)
	}
	adapter.validateURL = func(string) error { return nil }
	result, err := adapter.ProcessTelegramLink(context.Background(), Account{ID: "telegram-guest-42", Plan: "guest"}, LinkRequest{
		Actor: Actor{TelegramUserID: 42, ChatID: 99},
		URL:   "https://post.example.test/abc",
	})
	if err != nil {
		t.Fatalf("process link: %v", err)
	}
	if engine.startURL != "https://cdn.example.test/clip.mp4" || engine.resolved != "clip.mp4" {
		t.Fatalf("shared core calls start=%q resolved=%q", engine.startURL, engine.resolved)
	}
	if result.Title != "Example Clip" || len(result.Assets) != 1 {
		t.Fatalf("unexpected link result: %#v", result)
	}
	asset := result.Assets[0]
	if asset.FallbackReference != "download:task-1" || asset.SizeBytes != 5 || asset.Filename != "clip.mp4" {
		t.Fatalf("unsafe/unexpected asset: %#v", asset)
	}
}

func TestProductionGuestQuotaRequiresSharedStore(t *testing.T) {
	if _, err := NewAccountQuotaAdapter(nil, nil); err == nil {
		t.Fatal("nil guest quota store accepted")
	}
	if _, err := NewDevelopmentGuestQuotaStore(EnvironmentProduction); err == nil {
		t.Fatal("production accepted in-memory guest quota")
	}
}

func TestLinkIdentitySucceedsWithValidCode(t *testing.T) {
	const accountID = "427fcece-4e41-401a-8f7c-4f8d89b2bf4f"
	store := &fakeAccountStore{
		linkCodeIdentity: accounts.TelegramIdentity{
			TelegramID: 42,
			AccountID:  accountID,
			ChatID:     99,
			Status:     accounts.TelegramActive,
		},
		account: accounts.Account{ID: accountID, Plan: accounts.PlanFree, Status: accounts.AccountActive},
	}
	adapter := newAccountQuotaAdapter(store, 3, time.Now)

	account, err := adapter.LinkIdentity(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish}, "DA-ABCD1234-EFGH5678-IJKL9012-MNOP3456")
	if err != nil {
		t.Fatalf("link identity: %v", err)
	}
	if account.ID != accountID || account.Plan != string(accounts.PlanFree) {
		t.Fatalf("linked account = %#v, want plan free", account)
	}
}

func TestLinkIdentityRejectsInvalidCode(t *testing.T) {
	store := &fakeAccountStore{
		linkCodeErr: accounts.ErrInvalidLinkCode,
	}
	adapter := newAccountQuotaAdapter(store, 3, time.Now)

	_, err := adapter.LinkIdentity(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish}, "wrong")
	if err == nil {
		t.Fatal("invalid link code accepted")
	}
}

func TestLinkIdentityRejectsExpiredCode(t *testing.T) {
	store := &fakeAccountStore{
		linkCodeErr: accounts.ErrLinkCodeExpired,
	}
	adapter := newAccountQuotaAdapter(store, 3, time.Now)

	_, err := adapter.LinkIdentity(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish}, "DA-EXPIREDCODE-HERE-NOTREAL1234")
	if err == nil {
		t.Fatal("expired link code accepted")
	}
}

func TestLinkIdentityRejectsConsumedCode(t *testing.T) {
	store := &fakeAccountStore{
		linkCodeErr: accounts.ErrLinkCodeConsumed,
	}
	adapter := newAccountQuotaAdapter(store, 3, time.Now)

	_, err := adapter.LinkIdentity(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish}, "DA-CONSUMED1-CODE2-NOTREAL3")
	if err == nil {
		t.Fatal("consumed link code accepted")
	}
}

func TestLinkIdentityRejectsBannedIdentity(t *testing.T) {
	store := &fakeAccountStore{
		linkCodeErr: accounts.ErrTelegramBanned,
	}
	adapter := newAccountQuotaAdapter(store, 3, time.Now)

	_, err := adapter.LinkIdentity(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish}, "DA-BANNED123-ID456-NOTREAL7")
	if err == nil {
		t.Fatal("banned identity linked")
	}
}

func TestLinkIdentityRejectsAlreadyLinkedTelegram(t *testing.T) {
	store := &fakeAccountStore{
		linkCodeErr: accounts.ErrTelegramAlreadyLinked,
	}
	adapter := newAccountQuotaAdapter(store, 3, time.Now)

	_, err := adapter.LinkIdentity(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish}, "DA-CONFLICT1-TGID2-NOTREAL3")
	if err == nil {
		t.Fatal("cross-account link accepted")
	}
}

func TestLinkIdentityRejectsAlreadyLinkedAccount(t *testing.T) {
	store := &fakeAccountStore{
		linkCodeErr: accounts.ErrAccountAlreadyLinked,
	}
	adapter := newAccountQuotaAdapter(store, 3, time.Now)

	_, err := adapter.LinkIdentity(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish}, "DA-ACCTLINK1-CODE2-NOTREAL3")
	if err == nil {
		t.Fatal("account already linked accepted")
	}
}

func TestLinkIdentityRequiresStore(t *testing.T) {
	adapter := newAccountQuotaAdapter(nil, 3, time.Now)

	_, err := adapter.LinkIdentity(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish}, "DA-CODE1234-5678-9012-3456")
	if err == nil {
		t.Fatal("link identity without store accepted")
	}
}

func TestUnlinkIdentitySucceedsWhenLinked(t *testing.T) {
	const accountID = "427fcece-4e41-401a-8f7c-4f8d89b2bf4f"
	store := &fakeAccountStore{
		resolveIdentity: accounts.TelegramIdentity{
			TelegramID: 42,
			AccountID:  accountID,
			ChatID:     99,
			Status:     accounts.TelegramActive,
		},
	}
	adapter := newAccountQuotaAdapter(store, 3, time.Now)

	if err := adapter.UnlinkIdentity(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish}); err != nil {
		t.Fatalf("unlink identity: %v", err)
	}
}

func TestUnlinkIdentityNoOpWhenNotFound(t *testing.T) {
	store := &fakeAccountStore{
		resolveErr: accounts.ErrTelegramIdentityNotFound,
	}
	adapter := newAccountQuotaAdapter(store, 3, time.Now)

	if err := adapter.UnlinkIdentity(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish}); err != nil {
		t.Fatalf("unlink not-found identity: %v", err)
	}
}

func TestUnlinkIdentityNoOpWhenAlreadyUnlinked(t *testing.T) {
	store := &fakeAccountStore{
		resolveIdentity: accounts.TelegramIdentity{
			TelegramID: 42,
			AccountID:  "",
			ChatID:     99,
		},
	}
	adapter := newAccountQuotaAdapter(store, 3, time.Now)

	if err := adapter.UnlinkIdentity(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish}); err != nil {
		t.Fatalf("unlink already-unlinked identity: %v", err)
	}
}

func TestStatusReturnsLinkedQuota(t *testing.T) {
	const accountID = "427fcece-4e41-401a-8f7c-4f8d89b2bf4f"
	resetAt := time.Date(2026, 7, 12, 0, 0, 0, 0, time.UTC)
	store := &fakeAccountStore{
		identity: accounts.TelegramIdentity{
			TelegramID: 42,
			AccountID:  accountID,
			ChatID:     99,
			Status:     accounts.TelegramActive,
		},
		account: accounts.Account{ID: accountID, Plan: accounts.PlanPremium, Status: accounts.AccountActive, DailyQuotaLimit: 50},
		usage:   accounts.DailyUsage{Remaining: 37, ResetAt: resetAt},
	}
	adapter := newAccountQuotaAdapter(store, 3, time.Now)

	account, quota, err := adapter.Status(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish})
	if err != nil {
		t.Fatalf("linked status: %v", err)
	}
	if account.Plan != string(accounts.PlanPremium) || quota.Remaining != 37 || !quota.ResetAt.Equal(resetAt) {
		t.Fatalf("linked status = %#v %#v, want plan=premium remaining=37", account, quota)
	}
}

func TestStatusReturnsGuestQuotaWhenNotLinked(t *testing.T) {
	now := time.Date(2026, 7, 11, 12, 0, 0, 0, time.UTC)
	store := &fakeAccountStore{
		identity: accounts.TelegramIdentity{
			TelegramID: 42,
			AccountID:  "",
			ChatID:     99,
		},
	}
	adapter := newAccountQuotaAdapter(store, 3, func() time.Time { return now })

	account, quota, err := adapter.Status(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish})
	if err != nil {
		t.Fatalf("guest status: %v", err)
	}
	if account.Plan != "guest" || quota.Remaining != 3 {
		t.Fatalf("guest status = %#v %#v, want plan=guest remaining=3", account, quota)
	}
}

func TestStatusReturnsUnavailableForBannedIdentity(t *testing.T) {
	const accountID = "427fcece-4e41-401a-8f7c-4f8d89b2bf4f"
	store := &fakeAccountStore{
		identity: accounts.TelegramIdentity{
			TelegramID: 42,
			AccountID:  accountID,
			ChatID:     99,
			Status:     accounts.TelegramBanned,
		},
		account: accounts.Account{ID: accountID, Plan: accounts.PlanFree, Status: accounts.AccountActive},
	}
	adapter := newAccountQuotaAdapter(store, 3, time.Now)

	_, _, err := adapter.Status(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish})
	if !errors.Is(err, ErrAccountUnavailable) {
		t.Fatalf("banned status error = %v, want ErrAccountUnavailable", err)
	}
}

func TestStatusFallsBackToGuestWhenUnlinked(t *testing.T) {
	now := time.Date(2026, 7, 11, 12, 0, 0, 0, time.UTC)
	unlinkedAt := time.Date(2026, 7, 10, 0, 0, 0, 0, time.UTC)
	store := &fakeAccountStore{
		identity: accounts.TelegramIdentity{
			TelegramID: 42,
			AccountID:  "some-account",
			ChatID:     99,
			UnlinkedAt: &unlinkedAt,
			Status:     accounts.TelegramActive,
		},
	}
	adapter := newAccountQuotaAdapter(store, 3, func() time.Time { return now })

	account, quota, err := adapter.Status(context.Background(), Actor{TelegramUserID: 42, ChatID: 99, Locale: LocaleEnglish})
	if err != nil {
		t.Fatalf("unlinked status: %v", err)
	}
	if account.Plan != "guest" {
		t.Fatalf("unlinked status plan = %s, want guest", account.Plan)
	}
	if quota.Remaining != 3 {
		t.Fatalf("unlinked guest quota = %d, want 3", quota.Remaining)
	}
}

func TestValidateActorRejectsInvalidIDs(t *testing.T) {
	if err := validateActor(Actor{TelegramUserID: 0, ChatID: 99}); err == nil {
		t.Fatal("zero TelegramUserID accepted")
	}
	if err := validateActor(Actor{TelegramUserID: 42, ChatID: 0}); err == nil {
		t.Fatal("zero ChatID accepted")
	}
}

func TestMapLinkErrorReturnsDescriptiveErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"invalid", accounts.ErrInvalidLinkCode, "invalid link code"},
		{"expired", accounts.ErrLinkCodeExpired, "expired"},
		{"consumed", accounts.ErrLinkCodeConsumed, "already used"},
		{"banned", accounts.ErrTelegramBanned, "banned"},
		{"conflict_tg", accounts.ErrTelegramAlreadyLinked, "already linked"},
		{"conflict_account", accounts.ErrAccountAlreadyLinked, "active"},
		{"suspended", accounts.ErrAccountSuspended, "unavailable"},
		{"unknown", fmt.Errorf("some error"), "failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := mapLinkError(tt.err)
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("mapLinkError(%v) = %q, want contains %q", tt.err, err.Error(), tt.want)
			}
		})
	}
}
