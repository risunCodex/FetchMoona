package accounts

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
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
	if !emailRegex.MatchString(email) {
		return User{}, fmt.Errorf("%w: invalid email", ErrInvalidUserID)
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

type queryRower interface {
	QueryRow(context.Context, string, ...any) pgx.Row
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
