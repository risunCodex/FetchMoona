package accounts

import (
	"bytes"
	"context"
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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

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
