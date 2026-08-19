package accounts

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"encoding/base64"
	"encoding/json"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store is the canonical PostgreSQL-backed user repository.
type Store struct {
	pool         *pgxpool.Pool
	options      Options
	keyCoalescer *APIKeyLastSeenCoalescer
}

// SetKeyCoalescer attaches a bounded last-seen write coalescer to the store.
func (s *Store) SetKeyCoalescer(c *APIKeyLastSeenCoalescer) {
	s.keyCoalescer = c
}

// KeyCoalescer returns the attached last-seen coalescer, if configured.
func (s *Store) KeyCoalescer() *APIKeyLastSeenCoalescer {
	return s.keyCoalescer
}

// Touch records an API key usage via the attached coalescer.
func (s *Store) Touch(keyID string) {
	if s != nil && s.keyCoalescer != nil {
		s.keyCoalescer.Touch(keyID)
	}
}

// ──────────────────────────────────────────────
// Pool constructors
// ──────────────────────────────────────────────

// NewPool validates, opens, and pings a PostgreSQL pool.
func NewPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	return NewPoolWithConfig(ctx, databaseURL, 0, 0)
}

// PoolConfig configures the pgxpool connection lifecycle.
type PoolConfig struct {
	MaxConns          int32
	MinConns          int32
	MaxConnLifetime   time.Duration
	MaxConnIdleTime   time.Duration
	HealthCheckPeriod time.Duration
}

// NewPoolWithConfig creates a bounded pool when non-zero connection limits are supplied.
func NewPoolWithConfig(ctx context.Context, databaseURL string, maxConns, minConns int32) (*pgxpool.Pool, error) {
	return NewPoolWithPoolConfig(ctx, databaseURL, PoolConfig{MaxConns: maxConns, MinConns: minConns})
}

// NewPoolWithPoolConfig creates a pool configured with connection limits and lifecycle intervals.
func NewPoolWithPoolConfig(ctx context.Context, databaseURL string, poolCfg PoolConfig) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("accounts: parse pool config: %w", err)
	}
	if poolCfg.MaxConns > 0 {
		cfg.MaxConns = poolCfg.MaxConns
	}
	if poolCfg.MinConns > 0 {
		cfg.MinConns = poolCfg.MinConns
	}
	if poolCfg.MaxConnLifetime > 0 {
		cfg.MaxConnLifetime = poolCfg.MaxConnLifetime
	}
	if poolCfg.MaxConnIdleTime > 0 {
		cfg.MaxConnIdleTime = poolCfg.MaxConnIdleTime
	}
	if poolCfg.HealthCheckPeriod > 0 {
		cfg.HealthCheckPeriod = poolCfg.HealthCheckPeriod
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

// ──────────────────────────────────────────────
// Store lifecycle
// ──────────────────────────────────────────────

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
	if err := RunMigrations(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return NewStore(pool, options)
}

// Close releases all PostgreSQL resources. It is safe to call more than once.
func (s *Store) Close() {
	if s != nil && s.pool != nil {
		s.pool.Close()
	}
}

// Ping verifies the store can reach PostgreSQL without exposing the pool type.
func (s *Store) Ping(ctx context.Context) error {
	if s == nil || s.pool == nil {
		return fmt.Errorf("accounts: store is not initialized")
	}
	return s.pool.Ping(ctx)
}

// RegistrationAllowed reports whether this store may create new accounts.
func (s *Store) RegistrationAllowed() bool {
	return s.options.RegistrationAllowed
}

// ──────────────────────────────────────────────
// User CRUD
// ──────────────────────────────────────────────

// GetUser returns a user by ID.
func (s *Store) GetUser(ctx context.Context, userID string) (User, error) {
	if !validUUID(userID) {
		return User{}, ErrInvalidUserID
	}
	user, err := scanUser(s.pool.QueryRow(ctx, `
		SELECT id, email, username, password_hash, role, plan, daily_quota_limit, status,
		       session_version, security_changed_at, created_at, updated_at
		FROM users WHERE id = $1`, userID))
	if err == pgx.ErrNoRows {
		return User{}, ErrUserNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("accounts: get user: %w", err)
	}
	return user, nil
}

// GetUserByEmail returns a user by email (case-insensitive).
func (s *Store) GetUserByEmail(ctx context.Context, email string) (User, error) {
	user, err := scanUser(s.pool.QueryRow(ctx, `
		SELECT id, email, username, password_hash, role, plan, daily_quota_limit, status,
		       session_version, security_changed_at, created_at, updated_at
		FROM users WHERE LOWER(email) = LOWER($1)`, strings.TrimSpace(email)))
	if err == pgx.ErrNoRows {
		return User{}, ErrUserNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("accounts: get user by email: %w", err)
	}
	return user, nil
}

// GetUserByUsername returns a user by username.
func (s *Store) GetUserByUsername(ctx context.Context, username string) (User, error) {
	user, err := scanUser(s.pool.QueryRow(ctx, `
		SELECT id, email, username, password_hash, role, plan, daily_quota_limit, status,
		       session_version, security_changed_at, created_at, updated_at
		FROM users WHERE LOWER(username) = LOWER($1)`, strings.TrimSpace(username)))
	if err == pgx.ErrNoRows {
		return User{}, ErrUserNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("accounts: get user by username: %w", err)
	}
	return user, nil
}

// GetUserByEmailOrUsername resolves a user by email or username.
func (s *Store) GetUserByEmailOrUsername(ctx context.Context, identifier string) (User, error) {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return User{}, ErrInvalidCredentials
	}
	if strings.Contains(identifier, "@") {
		return s.GetUserByEmail(ctx, identifier)
	}
	return s.GetUserByUsername(ctx, identifier)
}

// CreateUser inserts a new user and atomically assigns admin to the first user.
func (s *Store) CreateUser(ctx context.Context, email, username, passwordHash string) (User, error) {
	if err := ValidateRegistrationEmail(email); err != nil {
		return User{}, err
	}
	username = strings.TrimSpace(username)
	if username == "" || len(username) > 64 {
		return User{}, ErrInvalidUsername
	}
	if len(passwordHash) < 60 {
		return User{}, ErrPasswordTooShort
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return User{}, fmt.Errorf("accounts: begin create user: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var count int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return User{}, fmt.Errorf("accounts: count users: %w", err)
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
		strings.ToLower(email), username, passwordHash, role, plan, DefaultQuota(plan)))
	if err != nil {
		if pgErr := pgError(err); pgErr != nil {
			switch {
			case pgErr.ConstraintName == "users_email_key":
				return User{}, ErrDuplicateEmail
			case pgErr.ConstraintName == "users_username_key":
				return User{}, ErrDuplicateUsername
			}
		}
		return User{}, fmt.Errorf("accounts: create user: %w", err)
	}
	if err := writeAuditEvent(ctx, tx, AuditEvent{
		ActorUserID:  user.ID,
		ActorKind:    "self",
		TargetUserID: user.ID,
		Action:       "user.register",
	}); err != nil {
		return User{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return User{}, fmt.Errorf("accounts: commit create user: %w", err)
	}
	return user, nil
}

// CountUsers returns the number of registered users.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var count int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return 0, fmt.Errorf("accounts: count users: %w", err)
	}
	return count, nil
}

// UpdateProfile updates a user's email and/or username with uniqueness checks.
func (s *Store) UpdateProfile(ctx context.Context, userID, email, username string, audit AuditEvent) error {
	if !validUUID(userID) {
		return ErrInvalidUserID
	}
	email = strings.TrimSpace(email)
	username = strings.TrimSpace(username)
	if email == "" && username == "" {
		return nil
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("accounts: begin update profile: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if email != "" {
		if err := ValidateRegistrationEmail(email); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE users SET email = $1, updated_at = now() WHERE id = $2`, strings.ToLower(email), userID)
		if err != nil {
			if pgErr := pgError(err); pgErr != nil && pgErr.ConstraintName == "users_email_key" {
				return ErrDuplicateEmail
			}
			return fmt.Errorf("accounts: update email: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrUserNotFound
		}
	}
	if username != "" {
		if len(username) > 64 {
			return ErrUsernameTooLong
		}
		tag, err := tx.Exec(ctx, `UPDATE users SET username = $1, updated_at = now() WHERE id = $2`, username, userID)
		if err != nil {
			if pgErr := pgError(err); pgErr != nil && pgErr.ConstraintName == "users_username_key" {
				return ErrDuplicateUsername
			}
			return fmt.Errorf("accounts: update username: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrUserNotFound
		}
	}
	audit.TargetUserID = userID
	if err := writeAuditEvent(ctx, tx, audit); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// UpdatePassword securely updates a user's password hash with audit.
func (s *Store) UpdatePassword(ctx context.Context, userID, newPasswordHash string, audit AuditEvent) error {
	if !validUUID(userID) {
		return ErrInvalidUserID
	}
	if len(newPasswordHash) < 60 {
		return ErrPasswordTooShort
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("accounts: begin update password: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE users SET password_hash = $1, security_changed_at = now(), updated_at = now()
		WHERE id = $2`, newPasswordHash, userID)
	if err != nil {
		return fmt.Errorf("accounts: update password: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrUserNotFound
	}
	audit.TargetUserID = userID
	if err := writeAuditEvent(ctx, tx, audit); err != nil {
		return err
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
		return ErrInvalidStatus
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("accounts: begin set user status: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE users SET status = $1, session_version = session_version + 1,
		security_changed_at = now(), updated_at = now()
		WHERE id = $2`, status, userID)
	if err != nil {
		return fmt.Errorf("accounts: set user status: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrUserNotFound
	}
	audit.TargetUserID = userID
	if err := writeAuditEvent(ctx, tx, audit); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ──────────────────────────────────────────────
// Internal helpers
// ──────────────────────────────────────────────

func pgError(err error) *pgErrorInfo {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return &pgErrorInfo{Code: pgErr.Code, ConstraintName: pgErr.ConstraintName}
	}
	return nil
}

type pgErrorInfo struct {
	Code           string
	ConstraintName string
}

// ──────────────────────────────────────────────
// Keyset cursor signing
// ──────────────────────────────────────────────

var ErrInvalidCursor = errors.New("accounts: invalid cursor")

type keysetCursor struct {
	Scope string    `json:"s"`
	Time  time.Time `json:"t"`
	ID    string    `json:"i"`
}

func (s *Store) encodeCursor(scope string, occurredAt time.Time, id string) (string, error) {
	payload, err := json.Marshal(keysetCursor{Scope: scope, Time: occurredAt.UTC(), ID: id})
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, []byte(s.options.TelemetryPepper))
	_, _ = mac.Write(payload)
	signed := append(payload, mac.Sum(nil)...)
	return base64.RawURLEncoding.EncodeToString(signed), nil
}

func (s *Store) decodeCursor(value, scope string) (keysetCursor, error) {
	if strings.TrimSpace(value) == "" {
		return keysetCursor{}, nil
	}
	signed, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(signed) <= sha256.Size {
		return keysetCursor{}, ErrInvalidCursor
	}
	payload, signature := signed[:len(signed)-sha256.Size], signed[len(signed)-sha256.Size:]
	mac := hmac.New(sha256.New, []byte(s.options.TelemetryPepper))
	_, _ = mac.Write(payload)
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return keysetCursor{}, ErrInvalidCursor
	}
	var cursor keysetCursor
	if json.Unmarshal(payload, &cursor) != nil || cursor.Scope != scope || cursor.Time.IsZero() || !validUUID(cursor.ID) {
		return keysetCursor{}, ErrInvalidCursor
	}
	return cursor, nil
}

func cursorScope(parts ...string) string {
	hash := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return base64.RawURLEncoding.EncodeToString(hash[:16])
}


// ──────────────────────────────────────────────
// Schema migrations
// ──────────────────────────────────────────────

// migrationFiles contains the complete, immutable account schema history.
//
//go:embed migrations/*
var migrationFiles embed.FS

const (
	migrationLockNamespace  int32 = 0x464d     // "FM"
	migrationLockResource   int32 = 0x41434354 // "ACCT"
	migrationCleanupTimeout       = 5 * time.Second
)

var migrationFilenamePattern = regexp.MustCompile(`^([0-9]{4})_([a-z0-9]+(?:_[a-z0-9]+)*)\.sql$`)

type migration struct {
	version  int64
	name     string
	filename string
	sql      string
	checksum [sha256.Size]byte
}

func (m migration) identity() string {
	if m.filename != "" {
		return m.filename
	}
	return fmt.Sprintf("%04d_%s.sql", m.version, m.name)
}

type appliedMigration struct {
	version  int64
	name     string
	checksum []byte
}

// RunMigrations applies every embedded account migration that is not already
// recorded in schema_migrations. A dedicated connection holds the session lock
// from history validation through the final commit.
func RunMigrations(ctx context.Context, pool *pgxpool.Pool) error {
	migrations, err := loadMigrations(migrationFiles)
	if err != nil {
		return err
	}
	return runMigrations(ctx, pool, migrations)
}

func loadMigrations(fsys fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, "migrations")
	if err != nil {
		return nil, fmt.Errorf("accounts: migrations directory: discover embedded migrations: %w", err)
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("accounts: migrations directory: no embedded migrations")
	}

	migrations := make([]migration, 0, len(entries))
	for _, entry := range entries {
		filename := entry.Name()
		identity := "migrations/" + filename
		if entry.IsDir() {
			return nil, fmt.Errorf("accounts: migration %s: directories are not valid migrations", identity)
		}
		version, name, err := parseMigrationFilename(filename)
		if err != nil {
			return nil, fmt.Errorf("accounts: migration %s: %w", identity, err)
		}
		contents, err := fs.ReadFile(fsys, identity)
		if err != nil {
			return nil, fmt.Errorf("accounts: migration %s: read embedded SQL: %w", identity, err)
		}
		if len(bytes.TrimSpace(contents)) == 0 {
			return nil, fmt.Errorf("accounts: migration %s: SQL is empty", identity)
		}
		if !utf8.Valid(contents) || bytes.IndexByte(contents, 0) >= 0 {
			return nil, fmt.Errorf("accounts: migration %s: SQL must be valid UTF-8 without NUL bytes", identity)
		}
		migrations = append(migrations, migration{
			version:  version,
			name:     name,
			filename: filename,
			sql:      string(contents),
			checksum: sha256.Sum256(contents),
		})
	}

	sort.Slice(migrations, func(i, j int) bool {
		if migrations[i].version == migrations[j].version {
			return migrations[i].filename < migrations[j].filename
		}
		return migrations[i].version < migrations[j].version
	})
	if err := validateMigrationSet(migrations); err != nil {
		return nil, err
	}
	return migrations, nil
}

func parseMigrationFilename(filename string) (int64, string, error) {
	matches := migrationFilenamePattern.FindStringSubmatch(filename)
	if matches == nil {
		return 0, "", fmt.Errorf("invalid filename; expected NNNN_name.sql")
	}
	version, err := strconv.ParseInt(matches[1], 10, 64)
	if err != nil || version == 0 {
		return 0, "", fmt.Errorf("invalid version %q", matches[1])
	}
	return version, matches[2], nil
}

func validateMigrationSet(migrations []migration) error {
	if len(migrations) == 0 {
		return fmt.Errorf("accounts: migrations directory: no migrations to apply")
	}

	versions := make(map[int64]string, len(migrations))
	names := make(map[string]string, len(migrations))
	for i, migration := range migrations {
		identity := migration.identity()
		version, name, err := parseMigrationFilename(migration.filename)
		if err != nil {
			return fmt.Errorf("accounts: migration %s: %w", identity, err)
		}
		if migration.version != version || migration.name != name {
			return fmt.Errorf("accounts: migration %s: parsed identity does not match migration metadata", identity)
		}
		if previous, exists := versions[migration.version]; exists {
			return fmt.Errorf("accounts: migration %s: duplicate version already used by %s", identity, previous)
		}
		versions[migration.version] = identity
		expectedVersion := int64(i + 1)
		if migration.version != expectedVersion {
			return fmt.Errorf("accounts: migration %s: version gap; expected %04d", identity, expectedVersion)
		}
		if previous, exists := names[migration.name]; exists {
			return fmt.Errorf("accounts: migration %s: duplicate name already used by %s", identity, previous)
		}
		names[migration.name] = identity
		if strings.TrimSpace(migration.sql) == "" {
			return fmt.Errorf("accounts: migration %s: SQL is empty", identity)
		}
		if checksum := sha256.Sum256([]byte(migration.sql)); checksum != migration.checksum {
			return fmt.Errorf("accounts: migration %s: checksum does not match SQL", identity)
		}
	}
	return nil
}

func runMigrations(ctx context.Context, pool *pgxpool.Pool, migrations []migration) (runErr error) {
	if pool == nil {
		return fmt.Errorf("accounts: migrations runner: non-nil pool is required")
	}
	if err := validateMigrationSet(migrations); err != nil {
		return err
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("accounts: migrations runner: acquire dedicated connection: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1, $2)`, migrationLockNamespace, migrationLockResource); err != nil {
		lockErr := fmt.Errorf("accounts: migrations runner: acquire advisory lock: %w", err)
		if closeErr := discardMigrationConnection(conn); closeErr != nil {
			return errors.Join(lockErr, closeErr)
		}
		return lockErr
	}
	defer func() {
		if err := unlockMigrationConnection(conn); err != nil {
			runErr = errors.Join(runErr, err)
		}
	}()

	if err := ensureMigrationTable(ctx, conn); err != nil {
		return err
	}
	applied, err := readAppliedMigrations(ctx, conn)
	if err != nil {
		return err
	}
	if err := validateAppliedMigrations(migrations, applied); err != nil {
		return err
	}

	for i := len(applied); i < len(migrations); i++ {
		if err := applyMigration(ctx, conn, migrations[i]); err != nil {
			return err
		}
	}
	return nil
}

func unlockMigrationConnection(conn *pgxpool.Conn) error {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), migrationCleanupTimeout)
	defer cancel()

	var unlocked bool
	if err := conn.QueryRow(cleanupCtx, `SELECT pg_advisory_unlock($1, $2)`, migrationLockNamespace, migrationLockResource).Scan(&unlocked); err == nil && unlocked {
		return nil
	} else {
		unlockErr := err
		if unlockErr == nil {
			unlockErr = fmt.Errorf("lock was not held by the dedicated connection")
		}
		if closeErr := discardMigrationConnection(conn); closeErr != nil {
			return fmt.Errorf("accounts: migrations runner: release advisory lock: %v; discard locked connection: %w", unlockErr, closeErr)
		}
		return fmt.Errorf("accounts: migrations runner: release advisory lock: %w", unlockErr)
	}
}

func discardMigrationConnection(conn *pgxpool.Conn) error {
	rawConn := conn.Hijack()
	closeCtx, cancel := context.WithTimeout(context.Background(), migrationCleanupTimeout)
	defer cancel()
	if err := rawConn.Close(closeCtx); err != nil {
		return fmt.Errorf("accounts: migrations runner: discard dedicated connection: %w", err)
	}
	return nil
}

func ensureMigrationTable(ctx context.Context, conn *pgxpool.Conn) error {
	const statement = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version BIGINT PRIMARY KEY CHECK (version > 0),
    name TEXT NOT NULL UNIQUE,
    checksum BYTEA NOT NULL CHECK (octet_length(checksum) = 32),
    applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
)`
	if _, err := conn.Exec(ctx, statement); err != nil {
		return fmt.Errorf("accounts: schema_migrations: create migration history table: %w", err)
	}
	return nil
}

func readAppliedMigrations(ctx context.Context, conn *pgxpool.Conn) ([]appliedMigration, error) {
	rows, err := conn.Query(ctx, `SELECT version, name, checksum FROM schema_migrations ORDER BY version`)
	if err != nil {
		return nil, fmt.Errorf("accounts: schema_migrations: read applied history: %w", err)
	}
	defer rows.Close()

	var applied []appliedMigration
	for rows.Next() {
		var migration appliedMigration
		if err := rows.Scan(&migration.version, &migration.name, &migration.checksum); err != nil {
			return nil, fmt.Errorf("accounts: schema_migrations: scan applied history: %w", err)
		}
		applied = append(applied, migration)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("accounts: schema_migrations: read applied history: %w", err)
	}
	return applied, nil
}

func validateAppliedMigrations(migrations []migration, applied []appliedMigration) error {
	versions := make(map[int64]struct{}, len(applied))
	names := make(map[string]int64, len(applied))
	for i, recorded := range applied {
		identity := fmt.Sprintf("version %04d", recorded.version)
		if _, exists := versions[recorded.version]; exists {
			return fmt.Errorf("accounts: migration %s: duplicate applied version", identity)
		}
		versions[recorded.version] = struct{}{}
		if previousVersion, exists := names[recorded.name]; exists {
			return fmt.Errorf("accounts: migration %s: duplicate applied name also recorded at version %04d", identity, previousVersion)
		}
		names[recorded.name] = recorded.version

		expectedVersion := int64(i + 1)
		if recorded.version != expectedVersion {
			return fmt.Errorf("accounts: migration %s: applied history gap; expected version %04d", identity, expectedVersion)
		}
		if i >= len(migrations) {
			return fmt.Errorf("accounts: migration %s: applied history has no embedded migration", identity)
		}
		embedded := migrations[i]
		if recorded.name != embedded.name {
			return fmt.Errorf("accounts: migration %s: applied name differs from embedded migration %s", identity, embedded.identity())
		}
		if len(recorded.checksum) != sha256.Size || !bytes.Equal(recorded.checksum, embedded.checksum[:]) {
			return fmt.Errorf("accounts: migration %s: applied checksum differs from embedded migration %s", identity, embedded.identity())
		}
	}
	return nil
}

func applyMigration(ctx context.Context, conn *pgxpool.Conn, migration migration) (applyErr error) {
	identity := migration.identity()
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("accounts: migration %s: begin transaction: %w", identity, err)
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), migrationCleanupTimeout)
		defer cancel()
		if err := tx.Rollback(cleanupCtx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			applyErr = errors.Join(applyErr, fmt.Errorf("accounts: migration %s: rollback transaction: %w", identity, err))
		}
	}()

	if _, err := tx.Exec(ctx, migration.sql, pgx.QueryExecModeSimpleProtocol); err != nil {
		return fmt.Errorf("accounts: migration %s: execute SQL: %w", identity, err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO schema_migrations (version, name, checksum) VALUES ($1, $2, $3)`,
		migration.version, migration.name, migration.checksum[:],
	); err != nil {
		return fmt.Errorf("accounts: migration %s: record applied history: %w", identity, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("accounts: migration %s: commit transaction: %w", identity, err)
	}
	committed = true
	return nil
}
