package accounts

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct {
	pool    *pgxpool.Pool
	options Options
}

// NewPool validates, opens, and pings a PostgreSQL pool for account state.
func NewPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	return NewPoolWithConfig(ctx, databaseURL, 0, 0)
}

// NewPoolWithConfig creates a bounded pool when non-zero connection limits are supplied.
func NewPoolWithConfig(ctx context.Context, databaseURL string, maxConns, minConns int32) (*pgxpool.Pool, error) {
	databaseURL = strings.TrimSpace(databaseURL)
	if databaseURL == "" {
		return nil, fmt.Errorf("accounts: DATABASE_URL is required")
	}
	if minConns < 0 || maxConns < 0 || (maxConns != 0 && minConns > maxConns) {
		return nil, fmt.Errorf("accounts: invalid PostgreSQL connection limits")
	}
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("accounts: parse DATABASE_URL: %w", err)
	}
	if maxConns != 0 {
		config.MaxConns = maxConns
	}
	config.MinConns = minConns
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("accounts: open PostgreSQL pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("accounts: ping PostgreSQL: %w", err)
	}
	return pool, nil
}

// NewStore wraps an already-open pgx pool. The caller remains responsible for
// running Migrate before first use, or may use Open for the safe startup path.
func NewStore(pool *pgxpool.Pool, options Options) (*Store, error) {
	if pool == nil {
		return nil, fmt.Errorf("accounts: PostgreSQL pool is required")
	}
	options = normalizedOptions(options)
	if err := validateOptions(options); err != nil {
		return nil, err
	}
	return &Store{pool: pool, options: options}, nil
}

// Open creates a pool, applies safe additive migrations and Console-user
// backfill, and closes the pool if setup fails.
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
	if err := store.RunMigrations(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return store, nil
}

// Close releases all PostgreSQL resources. It is safe to call more than once.
func (s *Store) Close() {
	if s != nil && s.pool != nil {
		s.pool.Close()
	}
}

// ResolveConsoleUser finds or creates the single canonical account for an
// existing Console user. It does not create console_users and fails when that
// user has not been provisioned by the Console migration.
func (s *Store) ResolveConsoleUser(ctx context.Context, consoleUserID string) (Account, error) {
	if !validUUID(consoleUserID) {
		return Account{}, ErrInvalidConsoleUserID
	}
	account, err := s.accountByConsoleUser(ctx, s.pool, consoleUserID)
	if err == nil {
		return account, nil
	}
	if err != pgx.ErrNoRows {
		return Account{}, fmt.Errorf("accounts: resolve Console account: %w", err)
	}

	_, err = s.pool.Exec(ctx, `
		INSERT INTO accounts (console_user_id, plan, daily_quota_limit)
		SELECT $1, policy.plan, policy.daily_quota_limit
		FROM account_entitlement_policies policy
		WHERE policy.plan = 'free'
		  AND EXISTS (SELECT 1 FROM console_users WHERE id = $1)
		ON CONFLICT (console_user_id) DO NOTHING`, consoleUserID)
	if err != nil {
		return Account{}, fmt.Errorf("accounts: create Console account: %w", err)
	}
	account, err = s.accountByConsoleUser(ctx, s.pool, consoleUserID)
	if err == pgx.ErrNoRows {
		return Account{}, ErrConsoleUserNotFound
	}
	if err != nil {
		return Account{}, fmt.Errorf("accounts: read Console account: %w", err)
	}
	return account, nil
}

func (s *Store) GetAccount(ctx context.Context, accountID string) (Account, error) {
	if !validUUID(accountID) {
		return Account{}, ErrInvalidAccountID
	}
	account, err := s.accountByID(ctx, s.pool, accountID)
	if err == pgx.ErrNoRows {
		return Account{}, ErrAccountNotFound
	}
	if err != nil {
		return Account{}, fmt.Errorf("accounts: get account: %w", err)
	}
	return account, nil
}

type queryRower interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *Store) accountByConsoleUser(ctx context.Context, db queryRower, consoleUserID string) (Account, error) {
	return scanAccount(db.QueryRow(ctx, `
		SELECT id, console_user_id, plan, daily_quota_limit, status, created_at, updated_at
		FROM accounts WHERE console_user_id = $1`, consoleUserID))
}

func (s *Store) accountByID(ctx context.Context, db queryRower, accountID string) (Account, error) {
	return scanAccount(db.QueryRow(ctx, `
		SELECT id, console_user_id, plan, daily_quota_limit, status, created_at, updated_at
		FROM accounts WHERE id = $1`, accountID))
}

func scanAccount(row pgx.Row) (Account, error) {
	var account Account
	if err := row.Scan(
		&account.ID,
		&account.ConsoleUserID,
		&account.Plan,
		&account.DailyQuotaLimit,
		&account.Status,
		&account.CreatedAt,
		&account.UpdatedAt,
	); err != nil {
		return Account{}, err
	}
	return account, nil
}

func accountStatusError(status AccountStatus) error {
	switch status {
	case AccountActive:
		return nil
	case AccountSuspended:
		return ErrAccountSuspended
	case AccountBanned:
		return ErrAccountBanned
	default:
		return fmt.Errorf("accounts: unrecognized account status %q", status)
	}
}

// SetAccountStatus atomically transitions an account to a new lifecycle state
// and writes the operator action to the audit trail. It rejects invalid
// transitions and unknown statuses; raw credentials or IPs are never stored.
func (s *Store) SetAccountStatus(ctx context.Context, accountID string, status AccountStatus, audit AuditEvent) error {
	if !validUUID(accountID) {
		return ErrInvalidAccountID
	}
	switch status {
	case AccountActive, AccountSuspended, AccountBanned:
	default:
		return ErrInvalidAccountStatus
	}
	audit.Action = "account.status.set"
	audit.TargetAccountID = accountID
	audit.Reason = RedactAuditReason(audit.Reason)
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("accounts: begin status change: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var current AccountStatus
	if err := tx.QueryRow(ctx, `SELECT status FROM accounts WHERE id = $1 FOR UPDATE`, accountID).Scan(&current); err == pgx.ErrNoRows {
		return ErrAccountNotFound
	} else if err != nil {
		return fmt.Errorf("accounts: lock account status: %w", err)
	}
	if current == status {
		return ErrAccountStatusUnchanged
	}
	if _, err := tx.Exec(ctx, `UPDATE accounts SET status = $2 WHERE id = $1`, accountID, status); err != nil {
		return fmt.Errorf("accounts: update account status: %w", err)
	}
	if err := writeAuditEvent(ctx, tx, audit); err != nil {
		return fmt.Errorf("accounts: audit account status: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("accounts: commit account status: %w", err)
	}
	return nil
}
