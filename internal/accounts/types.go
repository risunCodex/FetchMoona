// Package accounts owns canonical PostgreSQL-backed identity, quota, telemetry, Telegram linking, and runtime projections.
package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ──────────────────────────────────────────────
// Plans and quotas
// ──────────────────────────────────────────────

// Plan represents the entitlement tier for a user.
type Plan string

const (
	PlanFree    Plan = "free"
	PlanPremium Plan = "premium"
	PlanMax     Plan = "max"
)

// GuestQuotaLimit is the compile-time constant for guest extract/download
// quota per UTC calendar day.
const GuestQuotaLimit = 12

// Quota limits per plan per UTC calendar day resetting at 00:00 UTC.
const (
	GuestWebQuota      = 12   // anonymous web users
	GuestTelegramQuota = 30   // Telegram non-linked to account
	FreeWebQuota       = 30   // web free login
	FreeTelegramQuota  = 50   // Telegram linked to free account
	PremiumQuota       = 1000 // premium plan (all channels)
	MaxQuota           = 5000 // max plan (all channels)
)

// ChannelLimit returns the per-channel quota limit for a given plan.
func ChannelLimit(plan Plan, channel Channel) int {
	switch plan {
	case PlanPremium:
		return PremiumQuota
	case PlanMax:
		return MaxQuota
	default: // free
		switch channel {
		case ChannelTelegram:
			return FreeTelegramQuota
		default:
			return FreeWebQuota
		}
	}
}

// DefaultQuota returns the per-channel UTC calendar-day quota limit for a
// given plan. It seeds the legacy daily_quota_limit column in the users table.
func DefaultQuota(plan Plan) int {
	switch plan {
	case PlanPremium:
		return PremiumQuota
	case PlanMax:
		return MaxQuota
	default:
		return FreeWebQuota
	}
}

// ──────────────────────────────────────────────
// User identity types
// ──────────────────────────────────────────────

// UserRole represents the authorization role.
type UserRole string

const (
	UserRoleUser      UserRole = "user"
	UserRoleModerator UserRole = "moderator"
	UserRoleAdmin     UserRole = "admin"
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

// User is the merged identity/auth/entitlement row.
type User struct {
	ID                string
	Email             string
	Username          string
	PasswordHash      string
	Role              UserRole
	Plan              Plan
	DailyQuotaLimit   int
	Status            UserStatus
	SessionVersion    int64
	SecurityChangedAt time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// OAuthIdentityInput is a provider-verified external identity.
type OAuthIdentityInput struct {
	Provider     string
	Subject      string
	Email        string
	UsernameHint string
	LinkExisting bool
}

// ──────────────────────────────────────────────
// Quota types
// ──────────────────────────────────────────────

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

// ──────────────────────────────────────────────
// API key types
// ──────────────────────────────────────────────

// APIKey is a user-scoped API credential. Raw keys are never stored.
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

// ──────────────────────────────────────────────
// Telegram types
// ──────────────────────────────────────────────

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
	HideQuote        bool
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
}

// IssueTelegramLinkCodeInput requests a one-time link code for a user.
type IssueTelegramLinkCodeInput struct {
	UserID      string
	TTLMinutes  int
	ActorUserID string
	AuditReason string
}

// IssuedTelegramLinkCode is the one-time code and its expiry returned to the caller.
type IssuedTelegramLinkCode struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// ConsumeTelegramLinkCodeInput carries the raw code and Telegram metadata for linking.
type ConsumeTelegramLinkCodeInput struct {
	Code       string
	TelegramIdentity TelegramIdentityInput
}

// ──────────────────────────────────────────────
// Telemetry and audit types
// ──────────────────────────────────────────────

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
	Outcome         UsageOutcome
	Plan            string
	Cost            int
	ResponseStatus  int
	Route           string
	Platform        string
	IPPrefix        string
	UserAgentHash   string
	UserAgentFamily string
	RequestID       string
	Origin          string
	FetchSite       string
	RiskFlags       []string
	Metadata        map[string]any
}

// Telemetry is the normalized, privacy-safe telemetry projection.
type Telemetry struct {
	IPPrefix      string `json:"ipPrefix"`
	UserAgentHash string `json:"uaHash"`
	UserAgentFamily string `json:"uaFamily"`
	RequestID     string `json:"requestId"`
	Origin        string `json:"origin"`
	FetchSite     string `json:"fetchSite"`
}

// UsageEventRecord is the privacy-safe projection of one row in usage_events.
type UsageEventRecord struct {
	ID          string         `json:"id"`
	UserID      string         `json:"userId"`
	Channel     Channel        `json:"channel"`
	Operation   string         `json:"operation"`
	Outcome     UsageOutcome   `json:"outcome"`
	Plan        string         `json:"plan"`
	Cost        int            `json:"cost"`
	OccurredAt  time.Time      `json:"occurredAt"`
	RequestID   string         `json:"requestId,omitempty"`
	ResponseStatus int         `json:"responseStatus,omitempty"`
	Route       string         `json:"route,omitempty"`
	Platform    string         `json:"platform,omitempty"`
	Telemetry   map[string]any `json:"telemetry,omitempty"`
}

// ListUsageEventsInput is the validated query for ListUsageEvents.
type ListUsageEventsInput struct {
	UserID    string
	PerPage   int
	Cursor    string
	Channel   string
	Operation string
	Outcome   string
	Search    string
	From      string
	To        string
}

// UsageEventPage is the safe paginated activity page returned to one user.
type UsageEventPage struct {
	Events     []UsageEventRecord `json:"events"`
	PerPage    int                `json:"perPage"`
	HasMore    bool               `json:"hasMore"`
	NextCursor string             `json:"nextCursor,omitempty"`
}

// ──────────────────────────────────────────────
// Store options and interfaces
// ──────────────────────────────────────────────

// Options configures the Store behaviour.
type Options struct {
	RegistrationAllowed bool
	TelemetryPepper     string
	LinkCodeTTL         time.Duration
}

// QuotaService is the shared user-global entitlement boundary.
type QuotaService interface {
	Consume(ctx context.Context, input ConsumeInput) (ConsumeResult, error)
	ConsumeGuest(ctx context.Context, input GuestConsumeInput) (GuestConsumeResult, error)
	ConsumeAndWriteUsage(ctx context.Context, input ConsumeInput, event UsageEvent) (ConsumeResult, error)
}

// Repository is the canonical persistence contract used by trusted adapters.
type Repository interface {
	QuotaService
	GetUser(ctx context.Context, userID string) (User, error)
	GetUserByEmail(ctx context.Context, email string) (User, error)
	GetUserByUsername(ctx context.Context, username string) (User, error)
	CreateUser(ctx context.Context, email, username, passwordHash string) (User, error)
	RegistrationAllowed() bool
	AuthenticateOAuth(ctx context.Context, input OAuthIdentityInput) (User, error)
	CountUsers(ctx context.Context) (int, error)
	GetUserByEmailOrUsername(ctx context.Context, identifier string) (User, error)
	UpdateProfile(ctx context.Context, userID, email, username string, audit AuditEvent) error
	UpdatePassword(ctx context.Context, userID, newPasswordHash string, audit AuditEvent) error
	GetDailyUsage(ctx context.Context, userID string) (DailyUsage, error)
	GetGuestDailyUsage(ctx context.Context, channel Channel, identityHash string) (GuestConsumeResult, error)
	ResolveAPIKey(ctx context.Context, rawKey string) (ResolvedAPIKey, error)
	CreateAPIKey(ctx context.Context, input CreateAPIKeyInput) (CreatedAPIKey, error)
	RotateAPIKey(ctx context.Context, input RotateAPIKeyInput) (CreatedAPIKey, error)
	RevokeAPIKey(ctx context.Context, input RevokeAPIKeyInput) error
	ListAPIKeys(ctx context.Context, userID string) ([]APIKey, error)
	UpsertTelegramIdentity(ctx context.Context, input TelegramIdentityInput) (TelegramIdentity, error)
	ResolveTelegramIdentity(ctx context.Context, telegramID int64) (TelegramIdentity, error)
	ConsumeTelegram(ctx context.Context, input TelegramConsumeInput) (ConsumeResult, error)
	IssueTelegramLinkCode(ctx context.Context, input IssueTelegramLinkCodeInput) (IssuedTelegramLinkCode, error)
	ConsumeTelegramLinkCode(ctx context.Context, input ConsumeTelegramLinkCodeInput) (TelegramIdentity, error)
	GetTelegramIdentityForUser(ctx context.Context, userID string) (TelegramIdentity, error)
	UnlinkTelegram(ctx context.Context, userID string, audit AuditEvent) error
	ListUsers(ctx context.Context, input ListUsersInput) (UserPage, error)
	ListAuditEvents(ctx context.Context, userID string, limit int) ([]AuditEventRecord, error)
	SetUserPlan(ctx context.Context, userID string, plan Plan, audit AuditEvent) error
	SetUserStatus(ctx context.Context, userID string, status UserStatus, audit AuditEvent) error
	WriteUsageEvent(ctx context.Context, event UsageEvent) error
	WriteAuditEvent(ctx context.Context, event AuditEvent) error
	ListUsageEvents(ctx context.Context, input ListUsageEventsInput) (UsageEventPage, error)
}


// ──────────────────────────────────────────────
// Validation errors
// ──────────────────────────────────────────────

var (
	ErrInvalidEmail       = errors.New("accounts: invalid email")
	ErrInvalidUsername    = errors.New("accounts: invalid username")
	ErrUsernameTooLong    = errors.New("accounts: username too long")
	ErrEmailTooLong       = errors.New("accounts: email too long")
	ErrEmailDisposable    = errors.New("accounts: disposable email not allowed")
	ErrPasswordTooShort   = errors.New("accounts: password too short")
	ErrPasswordTooLong    = errors.New("accounts: password too long")
	ErrDuplicateEmail     = errors.New("accounts: email already registered")
	ErrDuplicateUsername  = errors.New("accounts: username already taken")
	ErrUserNotFound       = errors.New("accounts: user not found")
	ErrInvalidCredentials = errors.New("accounts: invalid credentials")
	ErrUserSuspended      = errors.New("accounts: user is suspended")
	ErrUserBanned         = errors.New("accounts: user is banned")
	ErrInvalidUserID      = errors.New("accounts: invalid user ID")
	ErrInvalidAPIKey      = errors.New("accounts: invalid API key")
	ErrAPIKeyRevoked      = errors.New("accounts: API key revoked")
	ErrAPIKeyNotFound     = errors.New("accounts: API key not found")
	ErrAPIKeyNotAllowed   = errors.New("accounts: API key not allowed for plan")
	ErrAPIKeyLimitReached = errors.New("accounts: API key limit reached")
	ErrInvalidKeyName     = errors.New("accounts: invalid API key name")
	ErrRegistrationClosed = errors.New("accounts: registration is closed")
	ErrInvalidPlan        = errors.New("accounts: invalid plan")
	ErrInvalidRole        = errors.New("accounts: invalid role")
	ErrInvalidStatus      = errors.New("accounts: invalid status")
	ErrInvalidAPIKeyName  = errors.New("accounts: invalid API key name")
	ErrInvalidChannel     = errors.New("accounts: invalid channel")
	ErrInvalidOperation   = errors.New("accounts: invalid operation")
	ErrInvalidCost        = errors.New("accounts: invalid cost")
	ErrInvalidOAuthIdentity  = errors.New("accounts: invalid OAuth identity")
	ErrOAuthLinkConsentRequired = errors.New("accounts: OAuth link consent required")
	ErrRegistrationDisabled = errors.New("accounts: registration is disabled")
	ErrInvalidUserStatus   = errors.New("accounts: invalid user status")
	ErrInvalidTelegramID    = errors.New("accounts: invalid Telegram ID")
	ErrTelegramIdentityNotFound = errors.New("accounts: Telegram identity not found")
	ErrTelegramUnlinked     = errors.New("accounts: Telegram account not linked")
	ErrTelegramBanned       = errors.New("accounts: Telegram account is banned")
	ErrTelegramAlreadyLinked = errors.New("accounts: Telegram account already linked")
	ErrInvalidLinkCode      = errors.New("accounts: invalid link code")
	ErrLinkCodeConsumed     = errors.New("accounts: link code already consumed")
	ErrLinkCodeExpired      = errors.New("accounts: link code expired")
	ErrUserAlreadyLinked    = errors.New("accounts: user already linked to a different Telegram account")
	ErrTelemetryRequiredField = errors.New("accounts: telemetry required field missing")
	ErrTelemetryPersistence = errors.New("accounts: telemetry persistence error")
	ErrQuotaExceeded        = errors.New("accounts: quota exceeded")
	ErrDisposableEmail      = errors.New("accounts: disposable email not allowed")
	ErrPlusEmailAlias       = errors.New("accounts: plus email alias not allowed")
	ErrTooManyEmailDots     = errors.New("accounts: too many dots in email")
	ErrEmailNotAllowed      = errors.New("accounts: email not allowed")
	ErrUserStatusUnchanged  = errors.New("accounts: user status is already set to the requested value")
	ErrUserPlanUnchanged    = errors.New("accounts: user plan is already set to the requested value")
)

// ──────────────────────────────────────────────
// Pure utility functions
// ──────────────────────────────────────────────

var emailRegex = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

// ValidateRegistrationEmail enforces the account-creation email policy.
func ValidateRegistrationEmail(email string) error {
	email = strings.TrimSpace(email)
	if email == "" || !emailRegex.MatchString(email) {
		return ErrInvalidEmail
	}
	if len(email) > 254 {
		return ErrEmailTooLong
	}
	if isDisposableDomain(email) {
		return ErrEmailDisposable
	}
	return nil
}

func isDisposableDomain(email string) bool {
	parts := strings.Split(email, "@")
	if len(parts) != 2 {
		return false
	}
	domain := strings.ToLower(parts[1])
	// Fast path: known disposable domains
	switch domain {
	case "mailinator.com", "guerrillamail.com", "tempmail.com", "throwaway.email",
		"yopmail.com", "sharklasers.com", "guerrillamailblock.com", "grr.la",
		"dispostable.com", "trashmail.com", "maildrop.cc":
		return true
	}
	return false
}

type queryRower interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

type scanner interface {
	Scan(...any) error
}

func scanUser(row scanner) (User, error) {
	var u User
	var roleStr, planStr, statusStr string
	if err := row.Scan(&u.ID, &u.Email, &u.Username, &u.PasswordHash, &roleStr, &planStr,
		&u.DailyQuotaLimit, &statusStr, &u.SessionVersion, &u.SecurityChangedAt,
		&u.CreatedAt, &u.UpdatedAt); err != nil {
		return User{}, err
	}
	u.Role = UserRole(roleStr)
	u.Plan = Plan(planStr)
	u.Status = UserStatus(statusStr)
	return u, nil
}

func userStatusError(status UserStatus) error {
	switch status {
	case UserActive:
		return nil
	case UserSuspended:
		return ErrUserSuspended
	case UserBanned:
		return ErrUserBanned
	default:
		return ErrUserBanned
	}
}
