// Package accounts owns canonical PostgreSQL-backed user identity, quota, keys,
// Telegram linking, and telemetry. It never stores raw API keys or link codes.
package accounts

import (
	"context"
	"encoding/json"
	"time"
)

// Plan represents the entitlement tier for a user.
type Plan string

const (
	PlanFree    Plan = "free"
	PlanPremium Plan = "premium"
	PlanCustom  Plan = "custom"
)

// DefaultQuota returns the daily quota limit for a given plan.
func DefaultQuota(plan Plan) int {
	switch plan {
	case PlanPremium:
		return 500
	case PlanCustom:
		return 5000
	default:
		return 25
	}
}

// UserRole represents the authorization role.
type UserRole string

const (
	UserRoleUser  UserRole = "user"
	UserRoleAdmin UserRole = "admin"
)

// UserStatus represents the lifecycle state of a user.
type UserStatus string

const (
	UserActive    UserStatus = "active"
	UserSuspended UserStatus = "suspended"
	UserBanned    UserStatus = "banned"
)

// Channel represents the source channel for a usage event.
type Channel string

const (
	ChannelWeb      Channel = "web"
	ChannelAPI      Channel = "api"
	ChannelTelegram Channel = "telegram"
)

// UsageOutcome represents the result of a billable operation.
type UsageOutcome string

const (
	UsageAllowed UsageOutcome = "allowed"
	UsageDenied  UsageOutcome = "denied"
	UsageFailed  UsageOutcome = "failed"
)

// User is the merged identity/auth/entitlement row replacing
// the old console_users + accounts split.
type User struct {
	ID              string
	Email           string
	Username        string
	PasswordHash    string
	Role            UserRole
	Plan            Plan
	DailyQuotaLimit int
	Status          UserStatus
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// APIKey is a user-scoped API credential.
type APIKey struct {
	ID                string
	UserID            string
	Name              string
	Scopes            []string
	RateLimitOverride json.RawMessage
	CreatedAt         time.Time
	LastUsedAt        *time.Time
	RevokedAt         *time.Time
}

// CreatedAPIKey wraps an APIKey with the one-time raw key string.
type CreatedAPIKey struct {
	APIKey
	// RawKey is returned only by CreateAPIKey and RotateAPIKey. Never persist or log it.
	RawKey string
}

// ResolvedAPIKey pairs an APIKey with its owning User.
type ResolvedAPIKey struct {
	APIKey
	User User
}

// CreateAPIKeyInput is the validated request to create a new API key.
type CreateAPIKeyInput struct {
	UserID            string
	Name              string
	Scopes            []string
	RateLimitOverride json.RawMessage
	ActorUserID       string
	AuditReason       string
}

// RotateAPIKeyInput is the validated request to rotate an existing API key.
type RotateAPIKeyInput struct {
	KeyID             string
	UserID            string
	Name              string
	Scopes            []string
	RateLimitOverride json.RawMessage
	ActorUserID       string
	AuditReason       string
}

// RevokeAPIKeyInput is the validated request to revoke an API key.
type RevokeAPIKeyInput struct {
	KeyID       string
	UserID      string
	ActorUserID string
	AuditReason string
}

// ConsumeInput is the validated request to charge a user's daily quota.
type ConsumeInput struct {
	UserID    string
	Channel   Channel
	Operation string
	Cost      int
	RequestID string
}

// ConsumeResult is the outcome of a quota consumption attempt.
type ConsumeResult struct {
	Allowed   bool
	Plan      string
	Used      int
	Limit     int
	Remaining int
	ResetAt   time.Time
}

// GuestConsumeInput is the validated request to charge guest quota.
type GuestConsumeInput struct {
	Channel      Channel
	IdentityHash string
	Operation    string
	Cost         int
}

// GuestConsumeResult is the outcome of a guest quota consumption attempt.
type GuestConsumeResult struct {
	Allowed   bool
	Plan      string
	Used      int
	Limit     int
	Remaining int
	ResetAt   time.Time
}

// GuestQuotaLimit is the compile-time constant for daily guest extract/download quota.
const GuestQuotaLimit = 20

// DailyUsage is the current UTC-day global quota snapshot for one user.
// Channel counters are attribution only and always sum to TotalUsed.
type DailyUsage struct {
	User         User
	UsageDate    time.Time
	TotalUsed    int
	WebUsed      int
	APIUsed      int
	TelegramUsed int
	Remaining    int
	ResetAt      time.Time
}

// TelegramIdentityStatus represents the state of a Telegram identity.
type TelegramIdentityStatus string

const (
	TelegramActive TelegramIdentityStatus = "active"
	TelegramBanned TelegramIdentityStatus = "banned"
)

// TelegramIdentity is the link between a Telegram account and a user.
type TelegramIdentity struct {
	TelegramID       int64
	UserID           string
	ChatID           int64
	UsernameSnapshot string
	Language         string
	Status           TelegramIdentityStatus
	LinkedAt         *time.Time
	UnlinkedAt       *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// TelegramIdentityInput carries the mutable Telegram metadata for upsert.
type TelegramIdentityInput struct {
	TelegramID       int64
	ChatID           int64
	UsernameSnapshot string
	Language         string
}

// TelegramConsumeInput charges the linked user's quota for a Telegram operation.
type TelegramConsumeInput struct {
	TelegramID int64
	Operation  string
	Cost       int
	RequestID  string
}

// IssueTelegramLinkCodeInput requests a one-time link code for a user.
type IssueTelegramLinkCodeInput struct {
	UserID      string
	ActorUserID string
	AuditReason string
}

// IssuedTelegramLinkCode is the one-time code and its expiry returned to the caller.
type IssuedTelegramLinkCode struct {
	Code      string
	ExpiresAt time.Time
}

// ConsumeTelegramLinkCodeInput carries the raw code and Telegram metadata for linking.
type ConsumeTelegramLinkCodeInput struct {
	Code             string
	TelegramIdentity TelegramIdentityInput
}

// AuditEvent records a user lifecycle or admin action.
type AuditEvent struct {
	ActorUserID  string
	ActorKind    string
	TargetUserID string
	Action       string
	Reason       string
	Metadata     map[string]any
}

// UsageEvent is a billable operation event for telemetry.
type UsageEvent struct {
	UserID          string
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

// Telemetry is the normalized, privacy-safe telemetry projection.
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

// ListUsageEventsInput is the validated query for ListUsageEvents. UserID is
// always required and enforced by the trusted adapter; search and pagination
// remain server-side only and never widen the result set beyond that user.
type ListUsageEventsInput struct {
	UserID  string
	Page    int
	PerPage int
	Search  string
}

// UsageEventPage is the safe paginated activity page returned to one user.
type UsageEventPage struct {
	Events  []UsageEventRecord `json:"events"`
	Page    int                `json:"page"`
	PerPage int                `json:"perPage"`
	Total   int                `json:"total"`
	HasMore bool               `json:"hasMore"`
}

// Options configures the Store behaviour.
type Options struct {
	LinkCodeTTL     time.Duration
	TelemetryPepper string
}

// QuotaService is the shared user-global entitlement boundary for web, API,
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
	GetUser(context.Context, string) (User, error)
	GetUserByEmail(context.Context, string) (User, error)
	GetUserByUsername(context.Context, string) (User, error)
	CreateUser(context.Context, string, string, string) (User, error)
	CountUsers(context.Context) (int, error)
	GetUserByEmailOrUsername(context.Context, string) (User, error)
	UpdateProfile(context.Context, string, string, string, AuditEvent) error
	UpdatePassword(context.Context, string, string, AuditEvent) error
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
	SetUserStatus(context.Context, string, UserStatus, AuditEvent) error
	WriteUsageEvent(context.Context, UsageEvent) error
	WriteAuditEvent(context.Context, AuditEvent) error
	ListUsageEvents(context.Context, ListUsageEventsInput) (UsageEventPage, error)
}

var _ Repository = (*Store)(nil)
