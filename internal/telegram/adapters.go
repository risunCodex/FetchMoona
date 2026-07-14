package telegram

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/accounts"
	"fetchmoona/internal/download"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/media"
	"fetchmoona/internal/security"
)

const defaultGuestDailyQuota = 3

// accountStore is the narrow account-domain dependency used by AccountQuotaAdapter.
// *accounts.Store satisfies it without exposing a second account persistence path.
type accountStore interface {
	UpsertTelegramIdentity(context.Context, accounts.TelegramIdentityInput) (accounts.TelegramIdentity, error)
	GetAccount(context.Context, string) (accounts.Account, error)
	ConsumeTelegram(context.Context, accounts.TelegramConsumeInput) (accounts.ConsumeResult, error)
	ConsumeTelegramLinkCode(context.Context, accounts.ConsumeTelegramLinkCodeInput) (accounts.TelegramIdentity, error)
	ResolveTelegramIdentity(context.Context, int64) (accounts.TelegramIdentity, error)
	GetDailyUsage(context.Context, string) (accounts.DailyUsage, error)
	UnlinkTelegram(context.Context, string, accounts.AuditEvent) error
}

// GuestQuotaStore reserves and reports the deliberately small entitlement for
// an unlinked Telegram identity. Production must inject a shared atomic store;
// the development-only in-memory implementation cannot coordinate replicas.
type GuestQuotaStore interface {
	Reserve(context.Context, int64) (Quota, error)
	Status(context.Context, int64) (Quota, error)
}

// AccountQuotaAdapter binds a Telegram principal to the canonical account Store.
// An unlinked identity is handled only through an injected bounded guest policy;
// a reachable Store error is never downgraded into guest access.
type AccountQuotaAdapter struct {
	store  accountStore
	guests GuestQuotaStore
}

// NewAccountQuotaAdapter creates the account/quota bridge used by the Telegram
// composition root. Store may be nil only when all callers use the bounded guest
// policy; guests is always required so production cannot fall back to memory.
func NewAccountQuotaAdapter(store accountStore, guests GuestQuotaStore) (*AccountQuotaAdapter, error) {
	if guests == nil {
		return nil, fmt.Errorf("telegram: bounded guest quota store is required")
	}
	return &AccountQuotaAdapter{store: store, guests: guests}, nil
}

func newAccountQuotaAdapter(store accountStore, guestLimit int, now func() time.Time) *AccountQuotaAdapter {
	return &AccountQuotaAdapter{store: store, guests: newGuestQuota(guestLimit, now)}
}

func (a *AccountQuotaAdapter) ReserveLink(ctx context.Context, actor Actor) (Account, Quota, error) {
	if err := validateActor(actor); err != nil {
		return Account{}, Quota{}, err
	}
	if a.store == nil {
		return a.reserveGuest(ctx, actor.TelegramUserID)
	}

	identity, err := a.store.UpsertTelegramIdentity(ctx, accounts.TelegramIdentityInput{
		TelegramID: actor.TelegramUserID,
		ChatID:     actor.ChatID,
		Language:   accountLanguage(actor.Locale),
	})
	if err != nil {
		return Account{}, Quota{}, fmt.Errorf("telegram: record account identity: %w", err)
	}
	if identity.AccountID == "" || identity.UnlinkedAt != nil {
		return a.reserveGuest(ctx, actor.TelegramUserID)
	}

	account, err := a.store.GetAccount(ctx, identity.AccountID)
	if err != nil {
		return Account{}, Quota{}, mapAccountError(err)
	}
	result, err := a.store.ConsumeTelegram(ctx, accounts.TelegramConsumeInput{
		TelegramID: actor.TelegramUserID,
		Operation:  "extract",
	})
	if err != nil {
		if errors.Is(err, accounts.ErrTelegramIdentityNotFound) || errors.Is(err, accounts.ErrTelegramUnlinked) {
			return a.reserveGuest(ctx, actor.TelegramUserID)
		}
		return Account{}, Quota{}, mapAccountError(err)
	}
	return telegramAccount(account), quotaFromConsume(result), nil
}

// LinkIdentity atomically consumes a one-time link code and binds the Telegram
// principal to an active account. Replays, expired codes, banned identities,
// and cross-account conflicts are rejected without changing identity ownership.
func (a *AccountQuotaAdapter) LinkIdentity(ctx context.Context, actor Actor, code string) (Account, error) {
	if err := validateActor(actor); err != nil {
		return Account{}, err
	}
	if a.store == nil {
		return Account{}, fmt.Errorf("telegram: account linking requires a canonical account store")
	}
	identity, err := a.store.ConsumeTelegramLinkCode(ctx, accounts.ConsumeTelegramLinkCodeInput{
		Code: code,
		TelegramIdentity: accounts.TelegramIdentityInput{
			TelegramID: actor.TelegramUserID,
			ChatID:     actor.ChatID,
			Language:   accountLanguage(actor.Locale),
		},
	})
	if err != nil {
		return Account{}, mapLinkError(err)
	}
	account, err := a.store.GetAccount(ctx, identity.AccountID)
	if err != nil {
		return Account{}, mapAccountError(err)
	}
	return telegramAccount(account), nil
}

// UnlinkIdentity detaches the Telegram principal from its linked account so
// future work uses the bounded guest policy. An already-unlinked identity is a
// no-op success.
func (a *AccountQuotaAdapter) UnlinkIdentity(ctx context.Context, actor Actor) error {
	if err := validateActor(actor); err != nil {
		return err
	}
	if a.store == nil {
		return fmt.Errorf("telegram: account unlinking requires a canonical account store")
	}
	identity, err := a.store.ResolveTelegramIdentity(ctx, actor.TelegramUserID)
	if err != nil {
		if errors.Is(err, accounts.ErrTelegramIdentityNotFound) {
			return nil
		}
		return fmt.Errorf("telegram: resolve identity for unlink: %w", err)
	}
	if identity.AccountID == "" || identity.UnlinkedAt != nil {
		return nil
	}
	return a.store.UnlinkTelegram(ctx, identity.AccountID, accounts.AuditEvent{ActorKind: "telegram_user"})
}

func (a *AccountQuotaAdapter) Status(ctx context.Context, actor Actor) (Account, Quota, error) {
	if err := validateActor(actor); err != nil {
		return Account{}, Quota{}, err
	}
	if a.store == nil {
		return a.statusGuest(ctx, actor.TelegramUserID)
	}

	identity, err := a.store.UpsertTelegramIdentity(ctx, accounts.TelegramIdentityInput{
		TelegramID: actor.TelegramUserID,
		ChatID:     actor.ChatID,
		Language:   accountLanguage(actor.Locale),
	})
	if err != nil {
		return Account{}, Quota{}, fmt.Errorf("telegram: record account identity: %w", err)
	}
	if identity.AccountID == "" || identity.UnlinkedAt != nil {
		return a.statusGuest(ctx, actor.TelegramUserID)
	}

	account, err := a.store.GetAccount(ctx, identity.AccountID)
	if err != nil {
		return Account{}, Quota{}, mapAccountError(err)
	}
	if identity.Status == accounts.TelegramBanned {
		return Account{}, Quota{}, ErrAccountUnavailable
	}

	usage, err := a.store.GetDailyUsage(ctx, identity.AccountID)
	if err != nil {
		return Account{}, Quota{}, mapAccountError(err)
	}
	return telegramAccount(account), Quota{Remaining: usage.Remaining, ResetAt: usage.ResetAt}, nil
}

func validateActor(actor Actor) error {
	if actor.TelegramUserID <= 0 || actor.ChatID == 0 {
		return ErrAccountUnavailable
	}
	return nil
}

func accountLanguage(locale Locale) string {
	if locale == LocaleIndonesian {
		return "id"
	}
	return "en"
}

func telegramAccount(account accounts.Account) Account {
	return Account{ID: account.ID, Plan: string(account.Plan)}
}

func quotaFromConsume(result accounts.ConsumeResult) Quota {
	return Quota{Remaining: result.Remaining, ResetAt: result.ResetAt}
}

func (a *AccountQuotaAdapter) reserveGuest(ctx context.Context, telegramUserID int64) (Account, Quota, error) {
	quota, err := a.guests.Reserve(ctx, telegramUserID)
	if err != nil {
		return Account{}, Quota{}, fmt.Errorf("telegram: reserve guest quota: %w", err)
	}
	return guestAccount(telegramUserID), quota, nil
}

func (a *AccountQuotaAdapter) statusGuest(ctx context.Context, telegramUserID int64) (Account, Quota, error) {
	quota, err := a.guests.Status(ctx, telegramUserID)
	if err != nil {
		return Account{}, Quota{}, fmt.Errorf("telegram: read guest quota: %w", err)
	}
	return guestAccount(telegramUserID), quota, nil
}

func mapAccountError(err error) error {
	if errors.Is(err, accounts.ErrQuotaExceeded) {
		return ErrQuotaExceeded
	}
	return fmt.Errorf("%w: %v", ErrAccountUnavailable, err)
}

func mapLinkError(err error) error {
	switch {
	case errors.Is(err, accounts.ErrInvalidLinkCode):
		return fmt.Errorf("telegram: invalid link code")
	case errors.Is(err, accounts.ErrLinkCodeExpired):
		return fmt.Errorf("telegram: link code expired")
	case errors.Is(err, accounts.ErrLinkCodeConsumed):
		return fmt.Errorf("telegram: link code already used")
	case errors.Is(err, accounts.ErrTelegramAlreadyLinked):
		return fmt.Errorf("telegram: Telegram identity is already linked to another account")
	case errors.Is(err, accounts.ErrAccountAlreadyLinked):
		return fmt.Errorf("telegram: account already has an active Telegram identity")
	case errors.Is(err, accounts.ErrTelegramBanned):
		return fmt.Errorf("telegram: Telegram identity is banned")
	case errors.Is(err, accounts.ErrAccountNotFound), errors.Is(err, accounts.ErrAccountSuspended), errors.Is(err, accounts.ErrAccountBanned):
		return fmt.Errorf("telegram: account is unavailable for linking")
	default:
		return fmt.Errorf("telegram: link code consumption failed")
	}
}

type guestQuota struct {
	mu     sync.Mutex
	limit  int
	now    func() time.Time
	byUser map[int64]guestUsage
}

type guestUsage struct {
	day  time.Time
	used int
}

func newGuestQuota(limit int, now func() time.Time) *guestQuota {
	if limit <= 0 {
		limit = defaultGuestDailyQuota
	}
	if now == nil {
		now = time.Now
	}
	return &guestQuota{limit: limit, now: now, byUser: make(map[int64]guestUsage)}
}

// NewDevelopmentGuestQuotaStore creates the process-local policy permitted
// only for explicit local development. Production must use RedisGuestQuotaStore.
func NewDevelopmentGuestQuotaStore(environment string) (GuestQuotaStore, error) {
	if environment != EnvironmentDevelopment {
		return nil, fmt.Errorf("telegram: in-memory guest quota is development-only")
	}
	return newGuestQuota(defaultGuestDailyQuota, time.Now), nil
}

func (g *guestQuota) Reserve(_ context.Context, telegramUserID int64) (Quota, error) {
	if telegramUserID <= 0 {
		return Quota{}, ErrAccountUnavailable
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	now, day, resetAt := g.quotaDayLocked()
	entry := g.byUser[telegramUserID]
	if !entry.day.Equal(day) {
		entry = guestUsage{day: day}
	}
	if entry.used >= g.limit {
		g.byUser[telegramUserID] = entry
		return Quota{Remaining: 0, ResetAt: resetAt}, ErrQuotaExceeded
	}
	entry.used++
	g.byUser[telegramUserID] = entry
	g.purgePriorDaysLocked(day)
	_ = now
	return Quota{Remaining: g.limit - entry.used, ResetAt: resetAt}, nil
}

func (g *guestQuota) Status(_ context.Context, telegramUserID int64) (Quota, error) {
	if telegramUserID <= 0 {
		return Quota{}, ErrAccountUnavailable
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	_, day, resetAt := g.quotaDayLocked()
	entry := g.byUser[telegramUserID]
	if !entry.day.Equal(day) {
		entry = guestUsage{day: day}
	}
	g.byUser[telegramUserID] = entry
	g.purgePriorDaysLocked(day)
	return Quota{Remaining: g.limit - entry.used, ResetAt: resetAt}, nil
}

func (g *guestQuota) quotaDayLocked() (time.Time, time.Time, time.Time) {
	now := g.now().UTC()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	return now, day, day.AddDate(0, 0, 1)
}

func (g *guestQuota) purgePriorDaysLocked(today time.Time) {
	for telegramUserID, entry := range g.byUser {
		if entry.day.Before(today) {
			delete(g.byUser, telegramUserID)
		}
	}
}

func guestAccount(telegramUserID int64) Account {
	return Account{ID: fmt.Sprintf("telegram-guest-%d", telegramUserID), Plan: "guest"}
}

// extractorRegistry and downloadEngine keep the shared-core adapter testable
// while production composes the existing concrete Registry and Engine.
type extractorRegistry interface {
	Extract(context.Context, string) (*extract.Result, error)
}

type downloadEngine interface {
	Start(context.Context, string, download.Config, string) (string, error)
	GetTask(string) (download.Task, bool)
	ResolvePath(string) string
}

// MediaCoreAdapter drives the current extraction Registry and download Engine
// directly. It does not call FetchMoona's HTTP API and it never exposes a media
// CDN URL as a Telegram delivery reference.
type MediaCoreAdapter struct {
	registry     extractorRegistry
	downloads    downloadEngine
	validateURL  func(string) error
	pollInterval time.Duration
}

func NewMediaCoreAdapter(registry extractorRegistry, downloads downloadEngine) (*MediaCoreAdapter, error) {
	if registry == nil || downloads == nil {
		return nil, fmt.Errorf("telegram: extractor registry and download engine are required")
	}
	return &MediaCoreAdapter{
		registry:     registry,
		downloads:    downloads,
		validateURL:  security.ValidateURL,
		pollInterval: 100 * time.Millisecond,
	}, nil
}

func (m *MediaCoreAdapter) ProcessTelegramLink(ctx context.Context, account Account, request LinkRequest) (LinkResult, error) {
	extracted, err := m.extractTelegramLink(ctx, account, request)
	if err != nil {
		return LinkResult{}, err
	}
	if extracted.ExtractProfile == extract.ProfileExternal {
		if choices := qualityOptions(extracted.Media); len(choices) > 1 {
			return LinkResult{Title: safeTitle(extracted.Title), QualityOptions: choices}, nil
		}
	}
	return m.downloadExtracted(ctx, request.Actor, extracted, extracted.Media)
}

// ProcessTelegramQuality starts one selected variant only after the owner-bound
// one-time callback is consumed. Quality selection is offered only for an
// unambiguous set of unique extractor-supplied quality labels.
func (m *MediaCoreAdapter) ProcessTelegramQuality(ctx context.Context, account Account, request LinkRequest, quality string) (LinkResult, error) {
	extracted, err := m.extractTelegramLink(ctx, account, request)
	if err != nil {
		return LinkResult{}, err
	}
	for _, item := range extracted.Media {
		if item.Quality == quality {
			return m.downloadExtracted(ctx, request.Actor, extracted, []extract.MediaItem{item})
		}
	}
	return LinkResult{}, fmt.Errorf("telegram: selected quality is unavailable")
}

func (m *MediaCoreAdapter) extractTelegramLink(ctx context.Context, account Account, request LinkRequest) (*extract.Result, error) {
	if strings.TrimSpace(account.ID) == "" || request.Actor.TelegramUserID <= 0 || request.Actor.ChatID == 0 {
		return nil, fmt.Errorf("telegram: account and actor are required for media processing")
	}
	request.URL = strings.TrimSpace(request.URL)
	if err := m.validateURL(request.URL); err != nil {
		return nil, fmt.Errorf("telegram: invalid link: %w", err)
	}
	extracted, err := m.registry.Extract(ctx, request.URL)
	if err != nil {
		return nil, fmt.Errorf("telegram: extract link: %w", err)
	}
	if extracted == nil || len(extracted.Media) == 0 {
		return nil, fmt.Errorf("telegram: extract link returned no media")
	}
	return extracted, nil
}

func (m *MediaCoreAdapter) downloadExtracted(ctx context.Context, actor Actor, extracted *extract.Result, items []extract.MediaItem) (LinkResult, error) {
	assets := make([]MediaAsset, 0, len(items))
	for _, item := range items {
		asset, err := m.downloadMedia(ctx, actor, extracted, item)
		if err != nil {
			return LinkResult{}, err
		}
		assets = append(assets, asset)
	}
	return LinkResult{Title: safeTitle(extracted.Title), Assets: assets}, nil
}

func qualityOptions(items []extract.MediaItem) []QualityOption {
	if len(items) < 2 || len(items) > telegramAlbumItemLimit {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	options := make([]QualityOption, 0, len(items))
	for _, item := range items {
		label := strings.TrimSpace(item.Quality)
		if label == "" {
			return nil
		}
		if _, duplicate := seen[label]; duplicate {
			return nil
		}
		seen[label] = struct{}{}
		options = append(options, QualityOption{Label: label})
	}
	return options
}

func (m *MediaCoreAdapter) downloadMedia(ctx context.Context, actor Actor, extracted *extract.Result, item extract.MediaItem) (MediaAsset, error) {
	if err := m.validateURL(item.URL); err != nil {
		return MediaAsset{}, fmt.Errorf("telegram: invalid extracted media URL: %w", err)
	}
	if item.AudioURL != "" {
		if err := m.validateURL(item.AudioURL); err != nil {
			return MediaAsset{}, fmt.Errorf("telegram: invalid extracted audio URL: %w", err)
		}
	}

	filename := item.Filename
	if filename == "" {
		filename = media.BuildFilename(media.FilenameConfig{
			Author:   extracted.Author,
			Title:    extracted.Title,
			PostID:   extracted.PostID,
			Platform: extracted.Platform,
			Ext:      media.ExtOrDefault(item.URL, "mp4"),
		})
	}
	filename, err := security.SafeFilename(filename)
	if err != nil {
		return MediaAsset{}, fmt.Errorf("telegram: invalid extracted media filename: %w", err)
	}

	id, err := m.downloads.Start(ctx, item.URL, download.Config{
		Filename: filename,
		Headers:  media.HeadersForCDN(item.URL),
		AudioURL: item.AudioURL,
	}, fmt.Sprintf("telegram:%d", actor.TelegramUserID))
	if err != nil {
		return MediaAsset{}, fmt.Errorf("telegram: start core download: %w", err)
	}
	task, err := m.awaitDownload(ctx, id)
	if err != nil {
		return MediaAsset{}, err
	}
	info, err := os.Stat(m.downloads.ResolvePath(task.OutputPath))
	if err != nil {
		return MediaAsset{}, fmt.Errorf("telegram: inspect core download: %w", err)
	}
	if !info.Mode().IsRegular() {
		return MediaAsset{}, fmt.Errorf("telegram: core download is not a regular file")
	}

	resolvedFilename, err := security.SafeFilename(filepath.Base(task.OutputPath))
	if err != nil {
		return MediaAsset{}, fmt.Errorf("telegram: invalid core output filename: %w", err)
	}
	return MediaAsset{
		ID:                id,
		Filename:          resolvedFilename,
		ContentType:       media.MIMEFromExt(filepath.Ext(resolvedFilename), "application/octet-stream"),
		SizeBytes:         info.Size(),
		FallbackReference: "download:" + id,
		UploadPath:        m.downloads.ResolvePath(task.OutputPath),
	}, nil
}

func (m *MediaCoreAdapter) awaitDownload(ctx context.Context, id string) (download.Task, error) {
	interval := m.pollInterval
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		task, found := m.downloads.GetTask(id)
		if !found {
			return download.Task{}, fmt.Errorf("telegram: core download task disappeared")
		}
		switch task.Status {
		case download.StatusCompleted:
			if task.OutputPath == "" {
				return download.Task{}, fmt.Errorf("telegram: completed core download has no output")
			}
			return task, nil
		case download.StatusFailed, download.StatusCancelled:
			return download.Task{}, fmt.Errorf("telegram: core download did not complete")
		}
		select {
		case <-ctx.Done():
			return download.Task{}, fmt.Errorf("telegram: wait for core download: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func safeTitle(title string) string {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return "Media ready"
	}
	if len(title) > 1024 {
		title = title[:1024]
	}
	return title
}

var _ AccountQuota = (*AccountQuotaAdapter)(nil)
var _ MediaCore = (*MediaCoreAdapter)(nil)
var _ QualitySelectableMediaCore = (*MediaCoreAdapter)(nil)
