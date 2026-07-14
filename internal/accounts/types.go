// Package accounts owns canonical PostgreSQL-backed account identity, quota, keys,
// Telegram linking, and account telemetry. It never stores raw API keys or link codes.
package accounts

import (
	"context"
	"encoding/json"
	"time"
)

type Plan string

const (
	PlanFree    Plan = "free"
	PlanPremium Plan = "premium"
	PlanCustom  Plan = "custom"
)

type AccountStatus string

const (
	AccountActive    AccountStatus = "active"
	AccountSuspended AccountStatus = "suspended"
	AccountBanned    AccountStatus = "banned"
)

type Channel string

const (
	ChannelWeb      Channel = "web"
	ChannelAPI      Channel = "api"
	ChannelTelegram Channel = "telegram"
)

type UsageOutcome string

const (
	UsageAllowed UsageOutcome = "allowed"
	UsageDenied  UsageOutcome = "denied"
	UsageFailed  UsageOutcome = "failed"
)

type Account struct {
	ID              string
	ConsoleUserID   string
	Plan            Plan
	DailyQuotaLimit int
	Status          AccountStatus
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type APIKey struct {
	ID                string
	AccountID         string
	Name              string
	Scopes            []string
	RateLimitOverride json.RawMessage
	CreatedAt         time.Time
	LastUsedAt        *time.Time
	RevokedAt         *time.Time
}

type CreatedAPIKey struct {
	APIKey
	// RawKey is returned only by CreateAPIKey and RotateAPIKey. Never persist or log it.
	RawKey string
}

type ResolvedAPIKey struct {
	APIKey
	Account Account
}

type CreateAPIKeyInput struct {
	AccountID          string
	Name               string
	Scopes             []string
	RateLimitOverride  json.RawMessage
	ActorAccountID     string
	ActorConsoleUserID string
	AuditReason        string
}

type RotateAPIKeyInput struct {
	KeyID              string
	AccountID          string
	Name               string
	Scopes             []string
	RateLimitOverride  json.RawMessage
	ActorAccountID     string
	ActorConsoleUserID string
	AuditReason        string
}

type RevokeAPIKeyInput struct {
	KeyID              string
	AccountID          string
	ActorAccountID     string
	ActorConsoleUserID string
	AuditReason        string
}

type ConsumeInput struct {
	AccountID string
	Channel   Channel
	Operation string
	Cost      int
	RequestID string
}

type ConsumeResult struct {
	Allowed   bool
	Plan      string
	Used      int
	Limit     int
	Remaining int
	ResetAt   time.Time
}

type GuestConsumeInput struct {
	Channel      Channel
	IdentityHash string
	Operation    string
	Cost         int
}

type GuestConsumeResult struct {
	Allowed   bool
	Plan      string
	Used      int
	Limit     int
	Remaining int
	ResetAt   time.Time
}

// DailyUsage is the current UTC-day global quota snapshot for one account.
// Channel counters are attribution only and always sum to TotalUsed.
type DailyUsage struct {
	Account      Account
	UsageDate    time.Time
	TotalUsed    int
	WebUsed      int
	APIUsed      int
	TelegramUsed int
	Remaining    int
	ResetAt      time.Time
}

type TelegramIdentityStatus string

const (
	TelegramActive TelegramIdentityStatus = "active"
	TelegramBanned TelegramIdentityStatus = "banned"
)

type TelegramIdentity struct {
	TelegramID       int64
	AccountID        string
	ChatID           int64
	UsernameSnapshot string
	Language         string
	Status           TelegramIdentityStatus
	LinkedAt         *time.Time
	UnlinkedAt       *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type TelegramIdentityInput struct {
	TelegramID       int64
	ChatID           int64
	UsernameSnapshot string
	Language         string
}

type TelegramConsumeInput struct {
	TelegramID int64
	Operation  string
	Cost       int
	RequestID  string
}

type IssueTelegramLinkCodeInput struct {
	AccountID          string
	ActorAccountID     string
	ActorConsoleUserID string
	AuditReason        string
}

type IssuedTelegramLinkCode struct {
	Code      string
	ExpiresAt time.Time
}

type ConsumeTelegramLinkCodeInput struct {
	Code             string
	TelegramIdentity TelegramIdentityInput
}

type AuditEvent struct {
	ActorAccountID     string
	ActorConsoleUserID string
	ActorKind          string
	TargetAccountID    string
	Action             string
	Reason             string
	Metadata           map[string]any
}

type UsageEvent struct {
	AccountID       string
	APIKeyID        string
	TelegramID      *int64
	Channel         Channel
	Operation       string
	Cost            int
	Outcome         UsageOutcome
	ResponseStatus  int
	RequestID       string
	Route           string
	IPPrefix        string
	UserAgentHash   string
	UserAgentFamily string
	Origin          string
	FetchSite       string
	RiskFlags       []string
	Metadata        map[string]any
}

type Telemetry struct {
	IPPrefix        string
	UserAgentHash   string
	UserAgentFamily string
	Origin          string
	FetchSite       string
}

// UsageEventRecord is the privacy-safe projection of one row in usage_events
// that is safe to expose back to the account owner. It deliberately excludes
// every caller-controlled telemetry field (IP prefix, UA hash, request ID,
// origin, fetch-site, metadata).
type UsageEventRecord struct {
	ID             string       `json:"id"`
	OccurredAt     time.Time    `json:"occurredAt"`
	Channel        Channel      `json:"channel"`
	Operation      string       `json:"operation"`
	Outcome        UsageOutcome `json:"outcome"`
	ResponseStatus int          `json:"responseStatus,omitempty"`
	Platform       string       `json:"platform,omitempty"`
	Route          string       `json:"route,omitempty"`
}

// ListUsageEventsInput is the validated query for ListUsageEvents. AccountID is
// always required and enforced by the trusted adapter; search and pagination
// remain server-side only and never widen the result set beyond that account.
type ListUsageEventsInput struct {
	AccountID string
	Page      int
	PerPage   int
	Search    string
}

// UsageEventPage is the safe paginated activity page returned to one account.
type UsageEventPage struct {
	Events  []UsageEventRecord `json:"events"`
	Page    int                `json:"page"`
	PerPage int                `json:"perPage"`
	Total   int                `json:"total"`
	HasMore bool               `json:"hasMore"`
}

type Options struct {
	LinkCodeTTL     time.Duration
	TelemetryPepper string
}

// QuotaService is the shared account-global entitlement boundary for web, API,
// and Telegram adapters. Callers may not implement per-channel quota pools.
type QuotaService interface {
	Consume(context.Context, ConsumeInput) (ConsumeResult, error)
	ConsumeGuest(context.Context, GuestConsumeInput) (GuestConsumeResult, error)
	// ConsumeAndWriteUsage commits an allowed charge and its mandatory usage
	// event together, so a telemetry storage failure cannot bill execution.
	ConsumeAndWriteUsage(context.Context, ConsumeInput, UsageEvent) (ConsumeResult, error)
}

// Repository is the canonical persistence contract used by trusted adapters.
// It deliberately exposes no raw credential storage or legacy JSON quota APIs.
type Repository interface {
	QuotaService
	ResolveConsoleUser(context.Context, string) (Account, error)
	GetAccount(context.Context, string) (Account, error)
	GetDailyUsage(context.Context, string) (DailyUsage, error)
	ResolveAPIKey(context.Context, string) (ResolvedAPIKey, error)
	CreateAPIKey(context.Context, CreateAPIKeyInput) (CreatedAPIKey, error)
	RotateAPIKey(context.Context, RotateAPIKeyInput) (CreatedAPIKey, error)
	RevokeAPIKey(context.Context, RevokeAPIKeyInput) error
	ListAPIKeys(context.Context, string) ([]APIKey, error)
	UpsertTelegramIdentity(context.Context, TelegramIdentityInput) (TelegramIdentity, error)
	ResolveTelegramIdentity(context.Context, int64) (TelegramIdentity, error)
	ConsumeTelegram(context.Context, TelegramConsumeInput) (ConsumeResult, error)
	IssueTelegramLinkCode(context.Context, IssueTelegramLinkCodeInput) (IssuedTelegramLinkCode, error)
	ConsumeTelegramLinkCode(context.Context, ConsumeTelegramLinkCodeInput) (TelegramIdentity, error)
	UnlinkTelegram(context.Context, string, AuditEvent) error
	SetAccountStatus(context.Context, string, AccountStatus, AuditEvent) error
	WriteUsageEvent(context.Context, UsageEvent) error
	WriteAuditEvent(context.Context, AuditEvent) error
	ListUsageEvents(context.Context, ListUsageEventsInput) (UsageEventPage, error)
}

var _ Repository = (*Store)(nil)
