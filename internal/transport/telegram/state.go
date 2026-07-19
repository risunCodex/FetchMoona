package telegram

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/accounts"
	"github.com/redis/go-redis/v9"
)

var (
	ErrAccountUnavailable = errors.New("telegram: account is unavailable")
	ErrQuotaExceeded      = errors.New("telegram: quota exceeded")
)

// Actor is the authenticated Telegram principal. Account and quota adapters
// must bind all authorization decisions to TelegramUserID, never to chat text.
type Actor struct {
	TelegramUserID int64
	ChatID         int64
	Locale         Locale
	HideQuote      bool
	MessageID      int64 // original user message ID, set for reply quoting
}

// Account is the opaque account identity established by the account domain.
type Account struct {
	ID    string
	Plan  string
	Admin bool
}

// Quota is safe to expose in a chat status response.
type Quota struct {
	Remaining int
	ResetAt   time.Time
}

// AccountQuota binds a Telegram actor to an account and atomically reserves a
// link operation before shared media processing begins. Implementations own
// persistence, idempotency, and distributed concurrency.
type AccountQuota interface {
	ResolveLocale(ctx context.Context, actor Actor) (Locale, error)
	ResolveHideQuote(ctx context.Context, actor Actor) (bool, error)
	SetLocale(ctx context.Context, actor Actor, locale Locale) error
	SetHideQuote(ctx context.Context, actor Actor, hide bool) error
	ReserveLink(ctx context.Context, actor Actor) (Account, Quota, error)
	Status(ctx context.Context, actor Actor) (Account, Quota, error)
	// LinkIdentity atomically consumes a one-time link code and binds the
	// Telegram actor to the correct active account exactly once.
	LinkIdentity(ctx context.Context, actor Actor, code string) (Account, error)
	// UnlinkIdentity detaches the Telegram actor from the linked account
	// so future work uses the bounded guest policy.
	UnlinkIdentity(ctx context.Context, actor Actor) error
}

// DocumentUpload names a bounded local artifact for Telegram's multipart API.
// Path is transport-internal and must never appear in a Bot API text field.
type DocumentUpload struct {
	Filename    string
	ContentType string
	SizeBytes   int64
	Path        string
}

type MediaKind string

const (
	MediaKindPhoto MediaKind = "photo"
	MediaKindVideo MediaKind = "video"
	MediaKindAudio MediaKind = "audio"
)

// MediaUpload carries one bounded artifact plus its user-visible attribution.
type MediaUpload struct {
	DocumentUpload
	Caption string
	Kind    MediaKind
	Buttons []URLButton

	// CallbackButtons are rendered in the same inline keyboard as Buttons,
	// grouped into rows of up to 2 buttons per row.
	CallbackButtons []CallbackButton

	// KeyboardRows, when non-empty, overrides the default 2-per-row grouping
	// so callers can pin the first button on its own row (e.g. Convert to MP3)
	// while the rest still flow side by side.
	KeyboardRows [][]InlineButton
}

// MediaAlbumItem is one photo or video entry in a Telegram media group.
// Telegram albums accept two through ten items and only photo/video media.
type MediaAlbumItem struct {
	DocumentUpload
	Kind MediaKind
}

// MediaAlbumUpload carries a gallery. Its caption is attached to the first
// item because Bot API media groups cannot carry inline keyboards.
type MediaAlbumUpload struct {
	Items   []MediaAlbumItem
	Caption string
}

// InlineButton is either a URL button (URL != "") or a callback button
// (CallbackData != ""). Exactly one must be set.
type InlineButton struct {
	Text         string
	URL          string
	CallbackData string
}

// CallbackButton is an opaque inline callback. CallbackData is a short token,
// never a source URL, CDN URL, credential, or account identifier.
type CallbackButton struct {
	Text         string
	CallbackData string
}

// URLButton is a Telegram inline URL button (never used for secrets).
type URLButton struct {
	Text string
	URL  string
}

// Messenger is the small Telegram output boundary used by commands. A direct
// Telegram HTTP implementation can satisfy it without a bot framework.
// Chat action types for SendChatAction (sendChatAction API).
const (
	ChatActionTyping          = "typing"
	ChatActionUploadPhoto     = "upload_photo"
	ChatActionRecordVideo     = "record_video"
	ChatActionUploadVideo     = "upload_video"
	ChatActionRecordVoice     = "record_voice"
	ChatActionUploadVoice     = "upload_voice"
	ChatActionUploadDocument  = "upload_document"
	ChatActionChooseSticker   = "choose_sticker"
	ChatActionFindLocation    = "find_location"
	ChatActionRecordVideoNote = "record_video_note"
	ChatActionUploadVideoNote = "upload_video_note"
)

type Messenger interface {
	SendMessage(ctx context.Context, chatID int64, text string) error
	SendMessageID(ctx context.Context, chatID int64, text string) (int64, error)
	EditMessage(ctx context.Context, chatID, messageID int64, text string) error
	DeleteMessage(ctx context.Context, chatID, messageID int64) error
	SendChatAction(ctx context.Context, chatID int64, action string) error
	SendMedia(ctx context.Context, chatID int64, upload MediaUpload) error
	SendMediaAlbum(ctx context.Context, chatID int64, upload MediaAlbumUpload) error
	SendFallbackButton(ctx context.Context, chatID int64, text, callbackData string) error
	SendMenuButtons(ctx context.Context, chatID int64, text string, buttons []CallbackButton) error
	SendQualityButtons(ctx context.Context, chatID int64, text string, buttons []CallbackButton, extras ...URLButton) error
	AnswerCallback(ctx context.Context, callbackID, text string) error
}

const defaultGuestDailyQuota = 3

// accountStore is the narrow account-domain dependency used by AccountQuotaAdapter.
// *accounts.Store satisfies it without exposing a second account persistence path.
type accountStore interface {
	UpsertTelegramIdentity(context.Context, accounts.TelegramIdentityInput) (accounts.TelegramIdentity, error)
	GetUser(context.Context, string) (accounts.User, error)
	ConsumeTelegram(context.Context, accounts.TelegramConsumeInput) (accounts.ConsumeResult, error)
	ConsumeTelegramLinkCode(context.Context, accounts.ConsumeTelegramLinkCodeInput) (accounts.TelegramIdentity, error)
	ResolveTelegramIdentity(context.Context, int64) (accounts.TelegramIdentity, error)
	SetTelegramHideQuote(context.Context, int64, bool) (accounts.TelegramIdentity, error)
	GetDailyUsage(context.Context, string) (accounts.DailyUsage, error)
	UnlinkTelegram(context.Context, string, accounts.AuditEvent) error
	IssueTelegramCallback(context.Context, string, int64, json.RawMessage, time.Time) error
	ConsumeTelegramCallback(context.Context, string, int64) (json.RawMessage, error)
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
	store    accountStore
	guests   GuestQuotaStore
	adminIDs map[int64]struct{}
}

// AccountQuotaOption configures trusted transport-only authorization policy.
type AccountQuotaOption func(*AccountQuotaAdapter) error

// WithAdminTelegramIDs allows the listed stable numeric Telegram identities to
// bypass Telegram quota charging. It never trusts usernames or chat text.
func WithAdminTelegramIDs(ids []int64) AccountQuotaOption {
	return func(adapter *AccountQuotaAdapter) error {
		for _, id := range ids {
			if id <= 0 {
				return fmt.Errorf("telegram: admin ID must be positive")
			}
			adapter.adminIDs[id] = struct{}{}
		}
		return nil
	}
}

// NewAccountQuotaAdapter creates the account/quota bridge used by the Telegram
// composition root. Store may be nil only when all callers use the bounded guest
// policy; guests is always required so production cannot fall back to memory.
func NewAccountQuotaAdapter(store accountStore, guests GuestQuotaStore, options ...AccountQuotaOption) (*AccountQuotaAdapter, error) {
	if guests == nil {
		return nil, fmt.Errorf("telegram: bounded guest quota store is required")
	}
	adapter := &AccountQuotaAdapter{store: store, guests: guests, adminIDs: make(map[int64]struct{})}
	for _, option := range options {
		if option == nil {
			continue
		}
		if err := option(adapter); err != nil {
			return nil, err
		}
	}
	return adapter, nil
}

func newAccountQuotaAdapter(store accountStore, guestLimit int, now func() time.Time) *AccountQuotaAdapter {
	return &AccountQuotaAdapter{store: store, guests: newGuestQuota(guestLimit, now), adminIDs: make(map[int64]struct{})}
}

func (a *AccountQuotaAdapter) isAdmin(telegramUserID int64) bool {
	_, ok := a.adminIDs[telegramUserID]
	return ok
}

func (a *AccountQuotaAdapter) ResolveLocale(ctx context.Context, actor Actor) (Locale, error) {
	if err := validateActor(actor); err != nil {
		return actor.Locale, err
	}
	if a.store == nil {
		return actor.Locale, nil
	}
	identity, err := a.store.ResolveTelegramIdentity(ctx, actor.TelegramUserID)
	if err == nil {
		return localeFor(identity.Language), nil
	}
	if !errors.Is(err, accounts.ErrTelegramIdentityNotFound) {
		return actor.Locale, fmt.Errorf("telegram: resolve locale: %w", err)
	}
	identity, err = a.store.UpsertTelegramIdentity(ctx, accounts.TelegramIdentityInput{
		TelegramID: actor.TelegramUserID,
		ChatID:     actor.ChatID,
		Language:   accountLanguage(actor.Locale),
	})
	if err != nil {
		return actor.Locale, fmt.Errorf("telegram: create locale preference: %w", err)
	}
	return localeFor(identity.Language), nil
}

func (a *AccountQuotaAdapter) ResolveHideQuote(ctx context.Context, actor Actor) (bool, error) {
	if err := validateActor(actor); err != nil {
		// Default is hidden captions until the user explicitly opts in.
		return true, err
	}
	if a.store == nil {
		return true, nil
	}
	identity, err := a.store.ResolveTelegramIdentity(ctx, actor.TelegramUserID)
	if err == nil {
		return identity.HideQuote, nil
	}
	if errors.Is(err, accounts.ErrTelegramIdentityNotFound) {
		return true, nil
	}
	return true, fmt.Errorf("telegram: resolve caption preference: %w", err)
}

func (a *AccountQuotaAdapter) SetHideQuote(ctx context.Context, actor Actor, hide bool) error {
	if err := validateActor(actor); err != nil {
		return err
	}
	if a.store == nil {
		return nil
	}
	if _, err := a.store.SetTelegramHideQuote(ctx, actor.TelegramUserID, hide); err != nil {
		if !errors.Is(err, accounts.ErrTelegramIdentityNotFound) {
			return fmt.Errorf("telegram: persist caption preference: %w", err)
		}
		if _, upsertErr := a.store.UpsertTelegramIdentity(ctx, accounts.TelegramIdentityInput{
			TelegramID: actor.TelegramUserID,
			ChatID:     actor.ChatID,
			Language:   accountLanguage(actor.Locale),
		}); upsertErr != nil {
			return fmt.Errorf("telegram: create caption preference: %w", upsertErr)
		}
		if _, err := a.store.SetTelegramHideQuote(ctx, actor.TelegramUserID, hide); err != nil {
			return fmt.Errorf("telegram: persist caption preference: %w", err)
		}
	}
	return nil
}

func (a *AccountQuotaAdapter) SetLocale(ctx context.Context, actor Actor, locale Locale) error {
	if err := validateActor(actor); err != nil {
		return err
	}
	if locale != LocaleIndonesian && locale != LocaleEnglish {
		return fmt.Errorf("telegram: unsupported locale")
	}
	if a.store == nil {
		return nil
	}
	_, err := a.store.UpsertTelegramIdentity(ctx, accounts.TelegramIdentityInput{
		TelegramID: actor.TelegramUserID,
		ChatID:     actor.ChatID,
		Language:   accountLanguage(locale),
	})
	if err != nil {
		return fmt.Errorf("telegram: persist locale: %w", err)
	}
	return nil
}

func (a *AccountQuotaAdapter) ReserveLink(ctx context.Context, actor Actor) (Account, Quota, error) {
	if err := validateActor(actor); err != nil {
		return Account{}, Quota{}, err
	}
	if a.isAdmin(actor.TelegramUserID) {
		return Account{ID: fmt.Sprintf("telegram-admin-%d", actor.TelegramUserID), Plan: "max", Admin: true}, Quota{Remaining: -1}, nil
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
	if identity.UserID == "" || identity.UnlinkedAt != nil {
		return a.reserveGuest(ctx, actor.TelegramUserID)
	}

	account, err := a.store.GetUser(ctx, identity.UserID)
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
		// Preserve ResetAt so the caller can show a human-friendly countdown
		// even when the charge was rejected.
		return Account{}, quotaFromConsume(result), mapAccountError(err)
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
	account, err := a.store.GetUser(ctx, identity.UserID)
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
	if identity.UserID == "" || identity.UnlinkedAt != nil {
		return nil
	}
	return a.store.UnlinkTelegram(ctx, identity.UserID, accounts.AuditEvent{ActorKind: "telegram_user"})
}

func (a *AccountQuotaAdapter) Status(ctx context.Context, actor Actor) (Account, Quota, error) {
	if err := validateActor(actor); err != nil {
		return Account{}, Quota{}, err
	}
	if a.isAdmin(actor.TelegramUserID) {
		return Account{ID: fmt.Sprintf("telegram-admin-%d", actor.TelegramUserID), Plan: "max", Admin: true}, Quota{Remaining: -1}, nil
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
	if identity.UserID == "" || identity.UnlinkedAt != nil {
		return a.statusGuest(ctx, actor.TelegramUserID)
	}

	account, err := a.store.GetUser(ctx, identity.UserID)
	if err != nil {
		return Account{}, Quota{}, mapAccountError(err)
	}
	if identity.Status == accounts.TelegramBanned {
		return Account{}, Quota{}, ErrAccountUnavailable
	}

	usage, err := a.store.GetDailyUsage(ctx, identity.UserID)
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

func telegramAccount(user accounts.User) Account {
	return Account{ID: user.ID, Plan: string(user.Plan)}
}

func quotaFromConsume(result accounts.ConsumeResult) Quota {
	return Quota{Remaining: result.Remaining, ResetAt: result.ResetAt}
}

func (a *AccountQuotaAdapter) reserveGuest(ctx context.Context, telegramUserID int64) (Account, Quota, error) {
	quota, err := a.guests.Reserve(ctx, telegramUserID)
	if err != nil {
		// Quota exhaustion still carries the active window end. Keep it so the
		// delivery layer can render an accurate reset countdown.
		return Account{}, quota, fmt.Errorf("telegram: reserve guest quota: %w", err)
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
	case errors.Is(err, accounts.ErrUserAlreadyLinked):
		return fmt.Errorf("telegram: account already has an active Telegram identity")
	case errors.Is(err, accounts.ErrTelegramBanned):
		return fmt.Errorf("telegram: Telegram identity is banned")
	case errors.Is(err, accounts.ErrUserNotFound), errors.Is(err, accounts.ErrUserSuspended), errors.Is(err, accounts.ErrUserBanned):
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

var (
	ErrCallbackExpired = errors.New("telegram: callback expired")
	ErrCallbackOwner   = errors.New("telegram: callback owner mismatch")
	ErrCallbackReplay  = errors.New("telegram: callback already consumed")
)

// CallbackAction is opaque, owner-bound server-side state. The Telegram
// callback_data contains only its random token, never this action's fields.
type CallbackAction struct {
	Fallback *FallbackAction
	Quality  *QualityAction
	Mp3      *Mp3Action
}

// FallbackAction carries only a core-owned delivery reference, never a CDN URL.
type FallbackAction struct {
	AssetID   string
	Reference string
}

// QualityAction retains the original submitted post URL only inside the
// callback store so a one-time selection can begin a trusted in-process
// download. It is never encoded into Telegram callback data or a bot message.
type QualityAction struct {
	URL     string
	Quality string
}

// Mp3Action triggers a server-side conversion of the original post URL to
// audio and delivers the resulting MP3 through Telegram.
type Mp3Action struct {
	URL string
}

// CallbackStore must atomically consume a token for its owner. Production
// implementations must use a shared atomic store such as Redis.
type CallbackStore interface {
	Issue(ctx context.Context, ownerTelegramUserID int64, action CallbackAction) (string, error)
	Consume(ctx context.Context, ownerTelegramUserID int64, token string) (CallbackAction, error)
}

type callbackEntry struct {
	ownerID   int64
	action    CallbackAction
	expiresAt time.Time
}

// memoryCallbackStore is deliberately unexported and development-only. A
// process-local store cannot defend one-time callbacks across replicas or restarts.
type memoryCallbackStore struct {
	mu      sync.Mutex
	entries map[string]callbackEntry
	ttl     time.Duration
	now     func() time.Time
}

// NewDevelopmentCallbackStore creates the only in-memory implementation and
// refuses any environment except explicitly configured development.
func NewDevelopmentCallbackStore(environment string, ttl time.Duration) (CallbackStore, error) {
	if environment != EnvironmentDevelopment {
		return nil, fmt.Errorf("telegram: in-memory callback store is development-only")
	}
	if ttl <= 0 || ttl > 24*time.Hour {
		return nil, fmt.Errorf("telegram: callback TTL must be between 1ns and 24h")
	}
	return &memoryCallbackStore{
		entries: make(map[string]callbackEntry),
		ttl:     ttl,
		now:     time.Now,
	}, nil
}

func (s *memoryCallbackStore) Issue(_ context.Context, ownerTelegramUserID int64, action CallbackAction) (string, error) {
	if ownerTelegramUserID <= 0 {
		return "", fmt.Errorf("telegram: callback owner is required")
	}
	if err := validateCallbackAction(action); err != nil {
		return "", err
	}
	token, err := newCallbackToken()
	if err != nil {
		return "", err
	}
	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeExpiredLocked(now)
	s.entries[token] = callbackEntry{
		ownerID:   ownerTelegramUserID,
		action:    action,
		expiresAt: now.Add(s.ttl),
	}
	return token, nil
}

func (s *memoryCallbackStore) Consume(_ context.Context, ownerTelegramUserID int64, token string) (CallbackAction, error) {
	if ownerTelegramUserID <= 0 || token == "" {
		return CallbackAction{}, ErrCallbackOwner
	}
	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[token]
	if !ok {
		return CallbackAction{}, ErrCallbackReplay
	}
	if !now.Before(entry.expiresAt) {
		delete(s.entries, token)
		return CallbackAction{}, ErrCallbackExpired
	}
	if entry.ownerID != ownerTelegramUserID {
		return CallbackAction{}, ErrCallbackOwner
	}
	delete(s.entries, token)
	return entry.action, nil
}

func (s *memoryCallbackStore) setNowForTest(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
}

func (s *memoryCallbackStore) purgeExpiredLocked(now time.Time) {
	for token, entry := range s.entries {
		if !now.Before(entry.expiresAt) {
			delete(s.entries, token)
		}
	}
}

func newCallbackToken() (string, error) {
	var bytes [24]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", fmt.Errorf("telegram: generate callback token: %w", err)
	}
	return "fm1_" + base64.RawURLEncoding.EncodeToString(bytes[:]), nil
}

func validateCallbackAction(action CallbackAction) error {
	actions := 0
	if action.Fallback != nil {
		actions++
	}
	if action.Quality != nil {
		actions++
	}
	if action.Mp3 != nil {
		actions++
	}
	if actions != 1 {
		return fmt.Errorf("telegram: callback action must contain exactly one action")
	}
	if action.Fallback != nil {
		if action.Fallback.AssetID == "" || action.Fallback.Reference == "" {
			return fmt.Errorf("telegram: fallback callback action is incomplete")
		}
		if strings.Contains(action.Fallback.Reference, "://") {
			return fmt.Errorf("telegram: fallback callback reference must be opaque")
		}
		return nil
	}
	if action.Quality != nil {
		if strings.TrimSpace(action.Quality.URL) == "" || strings.TrimSpace(action.Quality.Quality) == "" {
			return fmt.Errorf("telegram: quality callback action is incomplete")
		}
		return nil
	}
	if strings.TrimSpace(action.Mp3.URL) == "" {
		return fmt.Errorf("telegram: MP3 callback action is incomplete")
	}
	return nil
}

const redisCallbackPrefix = "fetchmoona:telegram:callback:"

var consumeCallbackScript = redis.NewScript(`
local value = redis.call('GET', KEYS[1])
if not value then return {0} end
local owner = string.match(value, '"owner":(%-?%d+)')
if owner ~= ARGV[1] then return {1} end
redis.call('DEL', KEYS[1])
return {2, value}
`)

type redisCallbackRecord struct {
	Owner  int64          `json:"owner"`
	Action CallbackAction `json:"action"`
}

// RedisCallbackStore atomically binds callback tokens to one Telegram user and
// deletes each successfully consumed token. It is safe across bot replicas.
type RedisCallbackStore struct {
	client redis.UniversalClient
	ttl    time.Duration
}

// NewRedisCallbackStore validates Redis availability before the production bot
// declares readiness. The caller owns Close through the returned client lifecycle.
func NewRedisCallbackStore(ctx context.Context, redisURL string, ttl time.Duration) (*RedisCallbackStore, error) {
	if strings.TrimSpace(redisURL) == "" {
		return nil, fmt.Errorf("telegram: Redis URL is required")
	}
	if ttl <= 0 || ttl > 24*time.Hour {
		return nil, fmt.Errorf("telegram: callback TTL must be between 1ns and 24h")
	}
	options, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("telegram: parse Redis URL: %w", err)
	}
	client := redis.NewClient(options)
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("telegram: Redis unavailable: %w", err)
	}
	return &RedisCallbackStore{client: client, ttl: ttl}, nil
}

// Close releases the Redis connection pool.
func (s *RedisCallbackStore) Close() error {
	return s.client.Close()
}

// Issue stores a minimal owner-bound callback action with an expiring TTL.
func (s *RedisCallbackStore) Issue(ctx context.Context, ownerTelegramUserID int64, action CallbackAction) (string, error) {
	if ownerTelegramUserID <= 0 {
		return "", fmt.Errorf("telegram: callback owner is required")
	}
	if err := validateCallbackAction(action); err != nil {
		return "", err
	}
	token, err := newCallbackToken()
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(redisCallbackRecord{Owner: ownerTelegramUserID, Action: action})
	if err != nil {
		return "", fmt.Errorf("telegram: encode callback state: %w", err)
	}
	if err := s.client.Set(ctx, redisCallbackPrefix+token, payload, s.ttl).Err(); err != nil {
		return "", fmt.Errorf("telegram: store callback state: %w", err)
	}
	return token, nil
}

// Consume atomically verifies token ownership and removes it before returning
// the action, preventing replay even across concurrent bot replicas.
func (s *RedisCallbackStore) Consume(ctx context.Context, ownerTelegramUserID int64, token string) (CallbackAction, error) {
	if ownerTelegramUserID <= 0 || token == "" {
		return CallbackAction{}, ErrCallbackOwner
	}
	result, err := consumeCallbackScript.Run(ctx, s.client, []string{redisCallbackPrefix + token}, ownerTelegramUserID).StringSlice()
	if err != nil {
		return CallbackAction{}, fmt.Errorf("telegram: consume callback state: %w", err)
	}
	if len(result) == 0 {
		return CallbackAction{}, ErrCallbackReplay
	}
	switch result[0] {
	case "0":
		return CallbackAction{}, ErrCallbackReplay
	case "1":
		return CallbackAction{}, ErrCallbackOwner
	case "2":
		if len(result) != 2 {
			return CallbackAction{}, fmt.Errorf("telegram: corrupt callback script response")
		}
		var record redisCallbackRecord
		if err := json.Unmarshal([]byte(result[1]), &record); err != nil {
			return CallbackAction{}, fmt.Errorf("telegram: decode callback state: %w", err)
		}
		if record.Owner != ownerTelegramUserID || validateCallbackAction(record.Action) != nil {
			return CallbackAction{}, fmt.Errorf("telegram: corrupt callback state")
		}
		return record.Action, nil
	default:
		return CallbackAction{}, fmt.Errorf("telegram: unknown callback script response")
	}
}

var _ CallbackStore = (*RedisCallbackStore)(nil)

// callbackPersistence is the minimal durable capability API implemented by
// accounts.Store; keeping it narrow makes callback semantics testable in isolation.
type callbackPersistence interface {
	IssueTelegramCallback(context.Context, string, int64, json.RawMessage, time.Time) error
	ConsumeTelegramCallback(context.Context, string, int64) (json.RawMessage, error)
}

// PostgresCallbackStore keeps callback capabilities durable across process
// restarts and replicas. Redis remains dedicated to guest quota counters.
type PostgresCallbackStore struct {
	store callbackPersistence
	ttl   time.Duration
}

func NewPostgresCallbackStore(store callbackPersistence, ttl time.Duration) (*PostgresCallbackStore, error) {
	if store == nil {
		return nil, fmt.Errorf("telegram: PostgreSQL callback store requires account store")
	}
	if ttl <= 0 || ttl > 24*time.Hour {
		return nil, fmt.Errorf("telegram: callback TTL must be between 1ns and 24h")
	}
	return &PostgresCallbackStore{store: store, ttl: ttl}, nil
}

func (s *PostgresCallbackStore) Issue(ctx context.Context, ownerTelegramUserID int64, action CallbackAction) (string, error) {
	if ownerTelegramUserID <= 0 {
		return "", fmt.Errorf("telegram: callback owner is required")
	}
	if err := validateCallbackAction(action); err != nil {
		return "", err
	}
	token, err := newCallbackToken()
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(action)
	if err != nil {
		return "", fmt.Errorf("telegram: encode callback state: %w", err)
	}
	if err := s.store.IssueTelegramCallback(ctx, token, ownerTelegramUserID, payload, time.Now().Add(s.ttl)); err != nil {
		return "", fmt.Errorf("telegram: store callback state: %w", err)
	}
	return token, nil
}

func (s *PostgresCallbackStore) Consume(ctx context.Context, ownerTelegramUserID int64, token string) (CallbackAction, error) {
	payload, err := s.store.ConsumeTelegramCallback(ctx, token, ownerTelegramUserID)
	if errors.Is(err, accounts.ErrTelegramCallbackProcessing) {
		return CallbackAction{}, ErrCallbackReplay
	}
	if errors.Is(err, accounts.ErrTelegramCallbackOwner) {
		return CallbackAction{}, ErrCallbackOwner
	}
	if errors.Is(err, accounts.ErrTelegramCallbackNotFound) {
		return CallbackAction{}, ErrCallbackExpired
	}
	if err != nil {
		return CallbackAction{}, fmt.Errorf("telegram: consume callback state: %w", err)
	}
	var action CallbackAction
	if err := json.Unmarshal(payload, &action); err != nil || validateCallbackAction(action) != nil {
		return CallbackAction{}, fmt.Errorf("telegram: corrupt callback state")
	}
	return action, nil
}

var _ CallbackStore = (*PostgresCallbackStore)(nil)

const redisGuestQuotaPrefix = "fetchmoona:telegram:guest-quota:"

var reserveGuestQuotaScript = redis.NewScript(`
local used = redis.call('INCR', KEYS[1])
if used == 1 then redis.call('PEXPIRE', KEYS[1], ARGV[1]) end
local ttl = redis.call('PTTL', KEYS[1])
if ttl < 0 then ttl = 0 end
if used > tonumber(ARGV[2]) then
  redis.call('DECR', KEYS[1])
  return {-1, ttl}
end
return {tonumber(ARGV[2]) - used, ttl}
`)

// RedisGuestQuotaStore provides the bounded unlinked Telegram quota with an
// atomic Redis counter, so multiple production replicas share one entitlement.
type RedisGuestQuotaStore struct {
	client redis.UniversalClient
	limit  int
	now    func() time.Time
}

func NewRedisGuestQuotaStore(ctx context.Context, redisURL string, limit int) (*RedisGuestQuotaStore, error) {
	if strings.TrimSpace(redisURL) == "" {
		return nil, fmt.Errorf("telegram: Redis URL is required for guest quota")
	}
	if limit <= 0 {
		return nil, fmt.Errorf("telegram: guest quota limit must be positive")
	}
	options, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("telegram: parse guest quota Redis URL: %w", err)
	}
	client := redis.NewClient(options)
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("telegram: guest quota Redis unavailable: %w", err)
	}
	return &RedisGuestQuotaStore{client: client, limit: limit, now: time.Now}, nil
}

func (s *RedisGuestQuotaStore) Close() error {
	return s.client.Close()
}

func (s *RedisGuestQuotaStore) Reserve(ctx context.Context, telegramUserID int64) (Quota, error) {
	if telegramUserID <= 0 {
		return Quota{}, ErrAccountUnavailable
	}
	key, resetAt, ttl := s.keyAndReset(telegramUserID)
	vals, err := reserveGuestQuotaScript.Run(ctx, s.client, []string{key}, ttl.Milliseconds(), s.limit).Int64Slice()
	if err != nil {
		return Quota{}, fmt.Errorf("telegram: reserve Redis guest quota: %w", err)
	}
	if len(vals) < 1 {
		return Quota{}, fmt.Errorf("telegram: invalid Redis guest quota response")
	}
	remaining := vals[0]
	if len(vals) >= 2 && vals[1] > 0 {
		resetAt = s.now().UTC().Add(time.Duration(vals[1]) * time.Millisecond)
	}
	if remaining < 0 {
		return Quota{Remaining: 0, ResetAt: resetAt}, ErrQuotaExceeded
	}
	return Quota{Remaining: int(remaining), ResetAt: resetAt}, nil
}

func (s *RedisGuestQuotaStore) Status(ctx context.Context, telegramUserID int64) (Quota, error) {
	if telegramUserID <= 0 {
		return Quota{}, ErrAccountUnavailable
	}
	key, _, _ := s.keyAndReset(telegramUserID)
	used, err := s.client.Get(ctx, key).Int()
	if err == redis.Nil {
		// A window starts only on the first successful extract. Do not invent a
		// reset time just because the user opened /status before using quota.
		return Quota{Remaining: s.limit}, nil
	}
	if err != nil {
		return Quota{}, fmt.Errorf("telegram: read Redis guest quota: %w", err)
	}
	if used < 0 || used > s.limit {
		return Quota{}, fmt.Errorf("telegram: corrupt Redis guest quota state")
	}
	ttl, err := s.client.PTTL(ctx, key).Result()
	if err != nil {
		return Quota{}, fmt.Errorf("telegram: read Redis guest quota TTL: %w", err)
	}
	var resetAt time.Time
	if ttl > 0 {
		resetAt = s.now().UTC().Add(ttl)
	}
	return Quota{Remaining: s.limit - used, ResetAt: resetAt}, nil
}

func (s *RedisGuestQuotaStore) keyAndReset(telegramUserID int64) (string, time.Time, time.Duration) {
	now := s.now().UTC()
	key := fmt.Sprintf("%s%d", redisGuestQuotaPrefix, telegramUserID)
	resetAt := now.Add(6 * time.Hour)
	return key, resetAt, 6 * time.Hour
}

var _ GuestQuotaStore = (*RedisGuestQuotaStore)(nil)
