// Package accounts owns canonical PostgreSQL-backed identity, quota, telemetry, Telegram linking, and runtime projections.
package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	disposable "github.com/billionverify/disposable"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"regexp"
	"strings"
	"time"
)

// Plan represents the entitlement tier for a user.
type Plan string

const (
	PlanFree    Plan = "free"
	PlanPremium Plan = "premium"
	PlanMax     Plan = "max"
)

// GuestQuotaLimit is the compile-time constant for guest extract/download quota per 6h window.
const GuestQuotaLimit = 12

// Quota limits per plan per 6-hour rolling window.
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

// DefaultQuota returns the per-channel daily quota limit for a given plan
// (used as the legacy daily_quota_limit in the users table).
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

// OAuthIdentityInput is a provider-verified external identity.
type OAuthIdentityInput struct {
	Provider     string
	Subject      string
	Email        string
	UsernameHint string
	LinkExisting bool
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
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expiresAt"`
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
	UserID    string
	Page      int
	PerPage   int
	Search    string
	Channel   string
	From      string
	To        string
	Operation string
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
	LinkCodeTTL         time.Duration
	TelemetryPepper     string
	RegistrationAllowed bool
}

// QuotaService is the shared user-global entitlement boundary for web and Telegram adapters. Callers may not implement per-channel quota pools.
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
	RegistrationAllowed() bool
	AuthenticateOAuth(context.Context, OAuthIdentityInput) (User, error)
	CountUsers(context.Context) (int, error)
	GetUserByEmailOrUsername(context.Context, string) (User, error)
	UpdateProfile(context.Context, string, string, string, AuditEvent) error
	UpdatePassword(context.Context, string, string, AuditEvent) error
	GetDailyUsage(context.Context, string) (DailyUsage, error)
	GetGuestDailyUsage(context.Context, Channel, string) (GuestConsumeResult, error)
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
	GetTelegramIdentityForUser(context.Context, string) (TelegramIdentity, error)
	UnlinkTelegram(context.Context, string, AuditEvent) error
	ListUsers(context.Context, ListUsersInput) (UserPage, error)
	ListAuditEvents(context.Context, string, int) ([]AuditEventRecord, error)
	SetUserPlan(context.Context, string, Plan, AuditEvent) error
	SetUserStatus(context.Context, string, UserStatus, AuditEvent) error
	WriteUsageEvent(context.Context, UsageEvent) error
	WriteAuditEvent(context.Context, AuditEvent) error
	ListUsageEvents(context.Context, ListUsageEventsInput) (UsageEventPage, error)
}

var _ Repository = (*Store)(nil)

var (
	ErrInvalidUserID            = errors.New("accounts: invalid user ID")
	ErrUserNotFound             = errors.New("accounts: user not found")
	ErrUserSuspended            = errors.New("accounts: user is suspended")
	ErrUserBanned               = errors.New("accounts: user is banned")
	ErrInvalidUserStatus        = errors.New("accounts: invalid user status")
	ErrInvalidPlan              = errors.New("accounts: invalid plan")
	ErrUserPlanUnchanged        = errors.New("accounts: user plan is unchanged")
	ErrUserStatusUnchanged      = errors.New("accounts: user status is unchanged")
	ErrDuplicateEmail           = errors.New("accounts: email already in use")
	ErrDuplicateUsername        = errors.New("accounts: username already in use")
	ErrInvalidOAuthIdentity     = errors.New("accounts: invalid OAuth identity")
	ErrOAuthLinkConsentRequired = errors.New("accounts: OAuth link consent is required")
	ErrRegistrationDisabled     = errors.New("accounts: registration is disabled")
	ErrEmailNotAllowed          = errors.New("accounts: email address is not allowed")
	ErrDisposableEmail          = errors.New("accounts: temporary email is not allowed")
	ErrPlusEmailAlias           = errors.New("accounts: plus email aliases are not allowed")
	ErrTooManyEmailDots         = errors.New("accounts: email local part has too many dots")
	ErrQuotaExceeded            = errors.New("accounts: daily quota exceeded")
	ErrInvalidChannel           = errors.New("accounts: invalid channel")
	ErrInvalidOperation         = errors.New("accounts: invalid operation")
	ErrInvalidCost              = errors.New("accounts: invalid operation cost")
	ErrInvalidAPIKey            = errors.New("accounts: invalid API key")
	ErrAPIKeyNotFound           = errors.New("accounts: API key not found")
	ErrAPIKeyRevoked            = errors.New("accounts: API key is revoked")
	ErrInvalidKeyName           = errors.New("accounts: invalid API key name")
	ErrAPIKeyNotAllowed         = errors.New("accounts: plan does not allow API keys")
	ErrAPIKeyLimitReached       = errors.New("accounts: API key limit reached")
	ErrUUIDGeneratorMissing     = errors.New("accounts: gen_random_uuid() is required for account migrations")
	ErrInvalidTelegramID        = errors.New("accounts: invalid Telegram identity")
	ErrTelegramIdentityNotFound = errors.New("accounts: Telegram identity not found")
	ErrTelegramUnlinked         = errors.New("accounts: Telegram identity is not linked")
	ErrTelegramBanned           = errors.New("accounts: Telegram identity is banned")
	ErrInvalidLinkCode          = errors.New("accounts: invalid link code")
	ErrLinkCodeExpired          = errors.New("accounts: link code expired")
	ErrLinkCodeConsumed         = errors.New("accounts: link code already consumed")
	ErrTelegramAlreadyLinked    = errors.New("accounts: Telegram identity is linked to another user")
	ErrUserAlreadyLinked        = errors.New("accounts: user already has an active Telegram identity")
	ErrTelemetryRequiredField   = errors.New("accounts: telemetry required field is invalid")
	ErrTelemetryPersistence     = errors.New("accounts: required usage telemetry could not be persisted")
)

// Store is the canonical PostgreSQL-backed user repository.
type Store struct {
	pool    *pgxpool.Pool
	options Options
}

// NewPool validates, opens, and pings a PostgreSQL pool.
func NewPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	return NewPoolWithConfig(ctx, databaseURL, 0, 0)
}

// NewPoolWithConfig creates a bounded pool when non-zero connection limits are supplied.
func NewPoolWithConfig(ctx context.Context, databaseURL string, maxConns, minConns int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("accounts: parse pool config: %w", err)
	}
	if maxConns > 0 {
		cfg.MaxConns = int32(maxConns)
	}
	if minConns > 0 {
		cfg.MinConns = int32(minConns)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("accounts: create pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		return nil, fmt.Errorf("accounts: ping pool: %w", err)
	}
	return pool, nil
}

// NewStore wraps an already-open pgx pool. The caller remains responsible for
// running Migrate before first use.
func NewStore(pool *pgxpool.Pool, options Options) (*Store, error) {
	if pool == nil {
		return nil, fmt.Errorf("accounts: store requires a non-nil pool")
	}
	return &Store{pool: pool, options: normalizedOptions(options)}, nil
}

// Open creates a pool, applies safe additive migrations, and closes the pool
// if setup fails.
func Open(ctx context.Context, databaseURL string, options Options) (*Store, error) {
	pool, err := NewPool(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	store, err := NewStore(pool, options)
	if err != nil {
		pool.Close()
		return nil, err
	}
	if err := store.Migrate(ctx); err != nil {
		store.Close()
		return nil, err
	}
	return store, nil
}

// Close releases all PostgreSQL resources. It is safe to call more than once.
func (s *Store) Close() {
	if s.pool != nil {
		s.pool.Close()
	}
}

// Ping verifies the store can reach PostgreSQL without exposing the pool type.
func (s *Store) Ping(ctx context.Context) error {
	if s == nil || s.pool == nil {
		return fmt.Errorf("accounts: store is not configured")
	}
	return s.pool.Ping(ctx)
}

// GetUser returns a user by ID.
func (s *Store) GetUser(ctx context.Context, userID string) (User, error) {
	if !validUUID(userID) {
		return User{}, ErrInvalidUserID
	}
	return scanUser(s.pool.QueryRow(ctx, `
		SELECT id, email, username, password_hash, role, plan, daily_quota_limit, status,
		       created_at, updated_at
		FROM users WHERE id = $1`, userID))
}

// GetUserByEmail returns a user by email (case-insensitive).
func (s *Store) GetUserByEmail(ctx context.Context, email string) (User, error) {
	return scanUser(s.pool.QueryRow(ctx, `
		SELECT id, email, username, password_hash, role, plan, daily_quota_limit, status,
		       created_at, updated_at
		FROM users WHERE LOWER(email) = LOWER($1)`, strings.TrimSpace(email)))
}

// GetUserByUsername returns a user by username.
func (s *Store) GetUserByUsername(ctx context.Context, username string) (User, error) {
	return scanUser(s.pool.QueryRow(ctx, `
		SELECT id, email, username, password_hash, role, plan, daily_quota_limit, status,
		       created_at, updated_at
		FROM users WHERE username = $1`, strings.TrimSpace(username)))
}

// GetUserByEmailOrUsername resolves a user by email or username.
func (s *Store) GetUserByEmailOrUsername(ctx context.Context, identifier string) (User, error) {
	user, err := s.GetUserByEmail(ctx, identifier)
	if err == nil {
		return user, nil
	}
	return s.GetUserByUsername(ctx, identifier)
}

// CreateUser inserts a new user and atomically assigns admin to the first user.
func (s *Store) CreateUser(ctx context.Context, email, username, passwordHash string) (User, error) {
	if !s.options.RegistrationAllowed {
		return User{}, ErrRegistrationDisabled
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if err := ValidateRegistrationEmail(email); err != nil {
		return User{}, err
	}
	if err := ValidateUsername(username); err != nil {
		return User{}, err
	}
	if passwordHash == "" {
		return User{}, fmt.Errorf("accounts: password hash is required")
	}

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return User{}, fmt.Errorf("accounts: begin user creation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('fetchmoona.users.first-admin.v1'))`); err != nil {
		return User{}, fmt.Errorf("accounts: lock first user creation: %w", err)
	}

	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&count); err != nil {
		return User{}, fmt.Errorf("accounts: count users for creation: %w", err)
	}
	role := UserRoleUser
	if count == 0 {
		role = UserRoleAdmin
	}
	plan := PlanFree
	user, err := scanUser(tx.QueryRow(ctx, `
		INSERT INTO users (email, username, password_hash, role, plan, daily_quota_limit)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, email, username, password_hash, role, plan, daily_quota_limit, status,
		          created_at, updated_at`,
		email, username, passwordHash, role, plan, DefaultQuota(plan)))
	if err != nil {
		return User{}, fmt.Errorf("accounts: create user: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return User{}, fmt.Errorf("accounts: commit user creation: %w", err)
	}
	return user, nil
}

var emailRegex = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

// ValidateRegistrationEmail enforces the account-creation email policy.
func ValidateRegistrationEmail(email string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	if !ValidateEmail(email) {
		return ErrEmailNotAllowed
	}
	parts := strings.SplitN(email, "@", 2)
	local, domain := parts[0], parts[1]
	if strings.Contains(local, "+") {
		return ErrPlusEmailAlias
	}
	if strings.Count(local, ".") > 1 {
		return ErrTooManyEmailDots
	}
	if disposable.IsDomain(domain) {
		return ErrDisposableEmail
	}
	return nil
}

// RegistrationAllowed reports whether this store may create new accounts.
func (s *Store) RegistrationAllowed() bool { return s.options.RegistrationAllowed }

type queryRower interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

type scanner interface {
	Scan(...any) error
}

func scanUser(row pgx.Row) (User, error) {
	var user User
	var roleStr string
	var planStr string
	var statusStr string
	if err := row.Scan(
		&user.ID,
		&user.Email,
		&user.Username,
		&user.PasswordHash,
		&roleStr,
		&planStr,
		&user.DailyQuotaLimit,
		&statusStr,
		&user.CreatedAt,
		&user.UpdatedAt,
	); err != nil {
		return User{}, err
	}
	user.Role = UserRole(roleStr)
	user.Plan = Plan(planStr)
	user.Status = UserStatus(statusStr)
	return user, nil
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
		return fmt.Errorf("accounts: unrecognized user status %q", status)
	}
}

// SetUserStatus atomically transitions a user to a new lifecycle state.
// CountUsers returns the number of registered users.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var count int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&count); err != nil {
		return 0, fmt.Errorf("accounts: count users: %w", err)
	}
	return count, nil
}

// UpdateProfile updates a user's email and/or username with uniqueness checks.
// Empty strings in email/username mean "don't change this field".
func (s *Store) UpdateProfile(ctx context.Context, userID, email, username string, audit AuditEvent) error {
	if !validUUID(userID) {
		return ErrInvalidUserID
	}
	if email == "" && username == "" {
		return fmt.Errorf("%w: no fields to update", ErrInvalidUserID)
	}
	audit.Action = "user.profile.update"
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("accounts: begin profile update: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the user row
	var current User
	var roleStr, planStr, statusStr string
	if err := tx.QueryRow(ctx, `SELECT id, email, username, password_hash, role, plan, daily_quota_limit, status, created_at, updated_at FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(
		&current.ID, &current.Email, &current.Username, &current.PasswordHash,
		&roleStr, &planStr, &current.DailyQuotaLimit, &statusStr, &current.CreatedAt, &current.UpdatedAt,
	); err == pgx.ErrNoRows {
		return ErrUserNotFound
	} else if err != nil {
		return fmt.Errorf("accounts: lock user for profile update: %w", err)
	}

	newEmail := current.Email
	newUsername := current.Username
	if email != "" {
		if !emailRegex.MatchString(email) {
			return fmt.Errorf("%w: invalid email", ErrInvalidUserID)
		}
		newEmail = email
	}
	if username != "" {
		if err := ValidateUsername(username); err != nil {
			return err
		}
		newUsername = username
	}

	if _, err := tx.Exec(ctx, `UPDATE users SET email = $2, username = $3 WHERE id = $1`, userID, newEmail, newUsername); err != nil {
		if pgErr, ok := err.(*pgconn.PgError); ok && pgErr.Code == "23505" {
			if strings.Contains(pgErr.Message, "email") {
				return ErrDuplicateEmail
			}
			return ErrDuplicateUsername
		}
		return fmt.Errorf("accounts: update profile: %w", err)
	}

	if err := writeAuditEvent(ctx, tx, audit); err != nil {
		return fmt.Errorf("accounts: audit profile update: %w", err)
	}
	return tx.Commit(ctx)
}

// UpdatePassword securely updates a user's password hash with audit.
func (s *Store) UpdatePassword(ctx context.Context, userID, newPasswordHash string, audit AuditEvent) error {
	if !validUUID(userID) {
		return ErrInvalidUserID
	}
	if newPasswordHash == "" {
		return fmt.Errorf("accounts: password hash is required")
	}
	audit.Action = "user.password.update"
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("accounts: begin password update: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock and verify the user exists
	var current UserStatus
	if err := tx.QueryRow(ctx, `SELECT status FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&current); err == pgx.ErrNoRows {
		return ErrUserNotFound
	} else if err != nil {
		return fmt.Errorf("accounts: lock user for password update: %w", err)
	}

	if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, userID, newPasswordHash); err != nil {
		return fmt.Errorf("accounts: update password: %w", err)
	}

	if err := writeAuditEvent(ctx, tx, audit); err != nil {
		return fmt.Errorf("accounts: audit password update: %w", err)
	}
	return tx.Commit(ctx)
}

// SetUserStatus atomically transitions a user to a new lifecycle state.
func (s *Store) SetUserStatus(ctx context.Context, userID string, status UserStatus, audit AuditEvent) error {
	if !validUUID(userID) {
		return ErrInvalidUserID
	}
	switch status {
	case UserActive, UserSuspended, UserBanned:
	default:
		return ErrInvalidUserStatus
	}
	audit.Action = "user.status.set"
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("accounts: begin status change: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var current UserStatus
	if err := tx.QueryRow(ctx, `SELECT status FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&current); err == pgx.ErrNoRows {
		return ErrUserNotFound
	} else if err != nil {
		return fmt.Errorf("accounts: lock user status: %w", err)
	}
	if current == status {
		return ErrUserStatusUnchanged
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET status = $2 WHERE id = $1`, userID, status); err != nil {
		return fmt.Errorf("accounts: update user status: %w", err)
	}
	if err := writeAuditEvent(ctx, tx, audit); err != nil {
		return fmt.Errorf("accounts: audit user status: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("accounts: commit user status: %w", err)
	}
	return nil
}

// migrationSQL is the single additive DDL for the fresh DB schema (no legacy
// console_users or accounts needed). It creates all 10 active tables, indexes,
// the shared trigger function, and per-table triggers. It is idempotent and
// deliberately never references console_users or accounts.
const migrationSQL = `
-- ── 1: Users (merged console_users + accounts) ───────────────────────
CREATE TABLE IF NOT EXISTS users (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email           TEXT UNIQUE NOT NULL CHECK (email ~* '^[^\s@]+@[^\s@]+\.[^\s@]+$'),
    username        TEXT UNIQUE NOT NULL CHECK (char_length(username) BETWEEN 3 AND 32),
    password_hash   TEXT NOT NULL,
    role            TEXT NOT NULL DEFAULT 'user' CHECK (role IN ('user', 'admin')),
    plan            TEXT NOT NULL DEFAULT 'free' CHECK (plan IN ('free', 'premium', 'max')),
    daily_quota_limit INTEGER NOT NULL DEFAULT 25 CHECK (daily_quota_limit > 0),
    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'suspended', 'banned')),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ── 2: User API keys ─────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS user_oauth_identities (
    provider      TEXT NOT NULL CHECK (char_length(provider) BETWEEN 1 AND 32),
    subject       TEXT NOT NULL CHECK (char_length(subject) BETWEEN 1 AND 255),
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    email_snapshot TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, subject),
    UNIQUE (provider, user_id)
);

CREATE TABLE IF NOT EXISTS user_api_keys (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id             UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    key_hash            CHAR(64) NOT NULL UNIQUE,
    name                TEXT NOT NULL CHECK (char_length(name) BETWEEN 1 AND 120),
    scopes              JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(scopes) = 'array'),
    rate_limit_override JSONB,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at        TIMESTAMPTZ,
    revoked_at          TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS user_api_keys_active_user_idx
    ON user_api_keys(user_id) WHERE revoked_at IS NULL;

-- ── 3: User usage (6-hour rolling window, replaces user_daily_usage) ──
-- Ensure old daily-UTC tables are gone
DROP TABLE IF EXISTS user_daily_usage CASCADE;
DROP TABLE IF EXISTS guest_daily_usage CASCADE;

CREATE TABLE IF NOT EXISTS user_usage (
    user_id       UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    web_used      INTEGER NOT NULL DEFAULT 0 CHECK (web_used >= 0),
    telegram_used INTEGER NOT NULL DEFAULT 0 CHECK (telegram_used >= 0),
    api_used      INTEGER NOT NULL DEFAULT 0 CHECK (api_used >= 0),
    window_start  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ── 4: Guest usage (6-hour rolling window, replaces guest_daily_usage) ──
CREATE TABLE IF NOT EXISTS guest_usage (
    channel       TEXT NOT NULL CHECK (channel IN ('web', 'telegram', 'api')),
    identity_hash CHAR(64) NOT NULL CHECK (identity_hash ~ '^[0-9a-f]{64}$'),
    used          INTEGER NOT NULL DEFAULT 0 CHECK (used >= 0),
    window_start  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (channel, identity_hash)
);

-- ── 5: Telegram identities (user_id FK) ───────────────────────────────
CREATE TABLE IF NOT EXISTS telegram_identities (
    telegram_id       BIGINT PRIMARY KEY,
    user_id           UUID REFERENCES users(id) ON DELETE SET NULL,
    chat_id           BIGINT NOT NULL,
    username_snapshot TEXT,
    language          TEXT NOT NULL DEFAULT 'id' CHECK (language IN ('id', 'en')),
    hide_quote        BOOLEAN NOT NULL DEFAULT TRUE,
    status            TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'banned')),
    linked_at         TIMESTAMPTZ,
    unlinked_at       TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS telegram_identities_active_user_idx
    ON telegram_identities(user_id) WHERE user_id IS NOT NULL AND unlinked_at IS NULL;

-- ── 6: Telegram link codes (user_id FK) ───────────────────────────────
CREATE TABLE IF NOT EXISTS telegram_link_codes (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id             UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    code_hash           CHAR(64) NOT NULL UNIQUE,
    expires_at          TIMESTAMPTZ NOT NULL,
    consumed_at         TIMESTAMPTZ,
    consumed_telegram_id BIGINT,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS telegram_link_codes_pending_expiry_idx
    ON telegram_link_codes(expires_at) WHERE consumed_at IS NULL;

-- ── 7: Durable Telegram callback capabilities ────────────────────────
CREATE TABLE IF NOT EXISTS telegram_callback_actions (
    token          TEXT PRIMARY KEY CHECK (char_length(token) BETWEEN 8 AND 128),
    telegram_id    BIGINT NOT NULL,
    action         JSONB NOT NULL CHECK (jsonb_typeof(action) = 'object'),
    state          TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'processing')),
    expires_at     TIMESTAMPTZ NOT NULL,
    consumed_at    TIMESTAMPTZ,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS telegram_callback_actions_expiry_idx
    ON telegram_callback_actions(expires_at) WHERE state = 'pending';

-- ── Usage events ─────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS usage_events (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    occurred_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    user_id           UUID REFERENCES users(id) ON DELETE SET NULL,
    api_key_id        UUID REFERENCES user_api_keys(id) ON DELETE SET NULL,
    telegram_id       BIGINT,
    channel           TEXT NOT NULL CHECK (channel IN ('web', 'telegram', 'api')),
    operation         TEXT NOT NULL,
    cost              INTEGER NOT NULL DEFAULT 0 CHECK (cost >= 0),
    outcome           TEXT NOT NULL CHECK (outcome IN ('allowed', 'denied', 'failed')),
    response_status   SMALLINT,
    request_id        TEXT,
    route             TEXT,
    ip_prefix         INET,
    user_agent_hash   CHAR(64),
    user_agent_family TEXT,
    origin            TEXT,
    fetch_site        TEXT,
    risk_flags        JSONB NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(risk_flags) = 'array'),
    metadata          JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(metadata) = 'object')
);
CREATE INDEX IF NOT EXISTS usage_events_user_time_idx ON usage_events(user_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS usage_events_telegram_time_idx ON usage_events(telegram_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS usage_events_ip_time_idx ON usage_events(ip_prefix, occurred_at DESC);

-- ── 8: Audit events (single actor_user_id, no separate console_user) ──
CREATE TABLE IF NOT EXISTS audit_events (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    occurred_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    actor_user_id     UUID REFERENCES users(id) ON DELETE SET NULL,
    actor_kind        TEXT NOT NULL CHECK (actor_kind IN ('user', 'system', 'telegram_user')),
    target_user_id    UUID REFERENCES users(id) ON DELETE SET NULL,
    action            TEXT NOT NULL,
    reason            TEXT,
    metadata          JSONB NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(metadata) = 'object')
);
CREATE INDEX IF NOT EXISTS audit_events_target_time_idx ON audit_events(target_user_id, occurred_at DESC);

-- ── 9: Runtime tasks (user_id FK) ─────────────────────────────────────
CREATE TABLE IF NOT EXISTS runtime_tasks (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      UUID REFERENCES users(id) ON DELETE SET NULL,
    channel      TEXT NOT NULL CHECK (channel IN ('web', 'telegram', 'api')),
    operation    TEXT NOT NULL,
    status       TEXT NOT NULL,
    safe_label   TEXT,
    retry_count  INTEGER NOT NULL DEFAULT 0 CHECK (retry_count >= 0),
    failure_code TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at   TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    version      BIGINT NOT NULL DEFAULT 1
);
CREATE INDEX IF NOT EXISTS runtime_tasks_operator_recent_idx
    ON runtime_tasks (created_at DESC);
CREATE INDEX IF NOT EXISTS runtime_tasks_user_recent_idx
    ON runtime_tasks (user_id, created_at DESC)
    WHERE user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS runtime_tasks_status_idx
    ON runtime_tasks (status, created_at DESC);

-- Ensure additive columns/indexes exist on upgraded databases that predate API keys.
-- CREATE TABLE IF NOT EXISTS is a no-op on old usage_events, so indexes that need
-- api_key_id MUST run only after the additive ALTER TABLE below.
ALTER TABLE usage_events ADD COLUMN IF NOT EXISTS api_key_id UUID REFERENCES user_api_keys(id) ON DELETE SET NULL;
ALTER TABLE telegram_identities ADD COLUMN IF NOT EXISTS hide_quote BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE telegram_identities ALTER COLUMN hide_quote SET DEFAULT TRUE;
CREATE INDEX IF NOT EXISTS usage_events_key_time_idx ON usage_events(api_key_id, occurred_at DESC);

-- ── 10: Runtime events (user_id via task) ─────────────────────────────
CREATE TABLE IF NOT EXISTS runtime_events (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    task_id      UUID REFERENCES runtime_tasks(id) ON DELETE CASCADE,
    user_id      UUID REFERENCES users(id) ON DELETE SET NULL,
    event_type   TEXT NOT NULL,
    severity     TEXT NOT NULL CHECK (severity IN ('info', 'warning', 'error')),
    safe_detail  TEXT,
    occurred_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS runtime_events_recent_idx ON runtime_events (occurred_at DESC);
CREATE INDEX IF NOT EXISTS runtime_events_task_idx ON runtime_events (task_id, occurred_at DESC);

-- ── Normalize legacy plan naming ─────────────────────────────────────
DO $$
DECLARE constraint_name TEXT;
BEGIN
    FOR constraint_name IN SELECT conname FROM pg_constraint
        WHERE conrelid = 'users'::regclass AND contype = 'c' AND pg_get_constraintdef(oid) ILIKE '%plan%'
    LOOP EXECUTE format('ALTER TABLE users DROP CONSTRAINT %I', constraint_name); END LOOP;
END;
$$;
UPDATE users SET plan = 'max' WHERE plan = 'custom';
ALTER TABLE users ADD CONSTRAINT users_plan_check CHECK (plan IN ('free', 'premium', 'max'));
DO $$
DECLARE item RECORD;
BEGIN
    FOR item IN SELECT conrelid::regclass AS table_name, conname FROM pg_constraint
        WHERE contype = 'c' AND conrelid IN ('usage_events'::regclass, 'runtime_tasks'::regclass)
        AND (pg_get_constraintdef(oid) ILIKE '%channel%')
    LOOP EXECUTE format('ALTER TABLE %s DROP CONSTRAINT %I', item.table_name, item.conname); END LOOP;
END;
$$;
ALTER TABLE usage_events ADD CONSTRAINT usage_events_channel_check CHECK (channel IN ('web', 'telegram', 'api'));
ALTER TABLE runtime_tasks ADD CONSTRAINT runtime_tasks_channel_check CHECK (channel IN ('web', 'telegram', 'api'));

CREATE OR REPLACE FUNCTION user_platform_set_updated_at() RETURNS trigger AS $$
BEGIN
    NEW.updated_at = now();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- ── Per-table triggers ───────────────────────────────────────────────
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'users'::regclass AND tgname = 'users_set_updated_at') THEN
        CREATE TRIGGER users_set_updated_at BEFORE UPDATE ON users
        FOR EACH ROW EXECUTE FUNCTION user_platform_set_updated_at();
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'telegram_identities'::regclass AND tgname = 'telegram_identities_set_updated_at') THEN
        CREATE TRIGGER telegram_identities_set_updated_at BEFORE UPDATE ON telegram_identities
        FOR EACH ROW EXECUTE FUNCTION user_platform_set_updated_at();
    END IF;
END;
$$;
`

// RunMigrations applies the additive fresh DB schema. It creates the users
// table first and does not gate on console_users. No backfill is needed
// for a fresh database — there are no pre-existing console_users rows.
func (s *Store) RunMigrations(ctx context.Context) error {
	if s == nil || s.pool == nil {
		return fmt.Errorf("accounts: migration requires an open store")
	}

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("accounts: begin migrations: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Multiple API/bot replicas may start at once. A transaction-scoped lock
	// serializes DDL without leaving durable lock state.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('fetchmoona.users.schema.v1'))`); err != nil {
		return fmt.Errorf("accounts: acquire migration lock: %w", err)
	}
	// Verify gen_random_uuid() is available (built-in on PG 13+)
	var uuidGeneratorExists bool
	if err := tx.QueryRow(ctx, `SELECT to_regprocedure('gen_random_uuid()') IS NOT NULL`).Scan(&uuidGeneratorExists); err != nil {
		return fmt.Errorf("accounts: check UUID generator: %w", err)
	}
	if !uuidGeneratorExists {
		return ErrUUIDGeneratorMissing
	}
	if _, err := tx.Exec(ctx, migrationSQL, pgx.QueryExecModeSimpleProtocol); err != nil {
		return fmt.Errorf("accounts: apply migrations: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("accounts: commit migrations: %w", err)
	}
	return nil
}

// Migrate is an alias for RunMigrations for startup wiring.
func (s *Store) Migrate(ctx context.Context) error {
	return s.RunMigrations(ctx)
}
