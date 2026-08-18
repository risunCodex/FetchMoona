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

// User is the merged identity/auth/entitlement row replacing
// the old console_users + accounts split.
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
// running RunMigrations before first use.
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
	if err := RunMigrations(ctx, pool); err != nil {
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
	user, err := scanUser(s.pool.QueryRow(ctx, `
		SELECT id, email, username, password_hash, role, plan, daily_quota_limit, status,
		       session_version, security_changed_at, created_at, updated_at
		FROM users WHERE id = $1`, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrUserNotFound
	}
	return user, err
}

// GetUserByEmail returns a user by email (case-insensitive).
func (s *Store) GetUserByEmail(ctx context.Context, email string) (User, error) {
	return scanUser(s.pool.QueryRow(ctx, `
		SELECT id, email, username, password_hash, role, plan, daily_quota_limit, status,
		       session_version, security_changed_at, created_at, updated_at
		FROM users WHERE LOWER(email) = LOWER($1)`, strings.TrimSpace(email)))
}

// GetUserByUsername returns a user by username.
func (s *Store) GetUserByUsername(ctx context.Context, username string) (User, error) {
	return scanUser(s.pool.QueryRow(ctx, `
		SELECT id, email, username, password_hash, role, plan, daily_quota_limit, status,
		       session_version, security_changed_at, created_at, updated_at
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
		          session_version, security_changed_at, created_at, updated_at`,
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

func scanUser(row scanner) (User, error) {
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
		&user.SessionVersion,
		&user.SecurityChangedAt,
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

	if _, err := tx.Exec(ctx, `
		UPDATE users
		SET password_hash = $2,
			session_version = session_version + 1,
			security_changed_at = now()
		WHERE id = $1`, userID, newPasswordHash); err != nil {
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
	if _, err := tx.Exec(ctx, `
		UPDATE users
		SET status = $2,
			session_version = session_version + 1,
			security_changed_at = now()
		WHERE id = $1`, userID, status); err != nil {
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
