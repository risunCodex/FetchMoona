package accounts

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestLoadMigrationsOrdersByVersionAndChecksumsExactBytes(t *testing.T) {
	firstSQL := []byte("CREATE TABLE first_table (id bigint);\n")
	secondSQL := []byte("CREATE TABLE second_table (id bigint);\n\n")
	fsys := fstest.MapFS{
		"migrations/0002_second.sql": {Data: secondSQL},
		"migrations/0001_first.sql":  {Data: firstSQL},
	}

	got, err := loadMigrations(fsys)
	if err != nil {
		t.Fatalf("loadMigrations: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("migration count = %d, want 2", len(got))
	}

	wantSQL := [][]byte{firstSQL, secondSQL}
	wantNames := []string{"first", "second"}
	for i := range got {
		wantVersion := int64(i + 1)
		if got[i].version != wantVersion {
			t.Errorf("migration %d version = %d, want %d", i, got[i].version, wantVersion)
		}
		if got[i].name != wantNames[i] {
			t.Errorf("migration %d name = %q, want %q", i, got[i].name, wantNames[i])
		}
		if got[i].sql != string(wantSQL[i]) {
			t.Errorf("migration %d SQL was not preserved byte-for-byte", i)
		}
		if wantChecksum := sha256.Sum256(wantSQL[i]); got[i].checksum != wantChecksum {
			t.Errorf("migration %d checksum = %x, want %x", i, got[i].checksum, wantChecksum)
		}
	}
}

func TestLoadMigrationsRejectsInvalidSets(t *testing.T) {
	tests := []struct {
		name    string
		fsys    fs.FS
		wantErr string
	}{
		{
			name:    "missing directory",
			fsys:    fstest.MapFS{},
			wantErr: "migrations directory",
		},
		{
			name: "empty directory",
			fsys: fstest.MapFS{
				"migrations": {Mode: fs.ModeDir},
			},
			wantErr: "no embedded migrations",
		},
		{
			name: "nested directory",
			fsys: fstest.MapFS{
				"migrations/0001_nested.sql": {Mode: fs.ModeDir},
			},
			wantErr: "directories are not valid migrations",
		},
		{
			name: "short version",
			fsys: fstest.MapFS{
				"migrations/1_first.sql": {Data: []byte("SELECT 1;")},
			},
			wantErr: "invalid filename",
		},
		{
			name: "zero version",
			fsys: fstest.MapFS{
				"migrations/0000_first.sql": {Data: []byte("SELECT 1;")},
			},
			wantErr: "invalid version",
		},
		{
			name: "uppercase name",
			fsys: fstest.MapFS{
				"migrations/0001_First.sql": {Data: []byte("SELECT 1;")},
			},
			wantErr: "invalid filename",
		},
		{
			name: "hyphenated name",
			fsys: fstest.MapFS{
				"migrations/0001_bad-name.sql": {Data: []byte("SELECT 1;")},
			},
			wantErr: "invalid filename",
		},
		{
			name: "wrong extension",
			fsys: fstest.MapFS{
				"migrations/0001_first.txt": {Data: []byte("SELECT 1;")},
			},
			wantErr: "invalid filename",
		},
		{
			name: "duplicate version",
			fsys: fstest.MapFS{
				"migrations/0001_first.sql":  {Data: []byte("SELECT 1;")},
				"migrations/0001_second.sql": {Data: []byte("SELECT 2;")},
			},
			wantErr: "duplicate version",
		},
		{
			name: "duplicate name",
			fsys: fstest.MapFS{
				"migrations/0001_same.sql": {Data: []byte("SELECT 1;")},
				"migrations/0002_same.sql": {Data: []byte("SELECT 2;")},
			},
			wantErr: "duplicate name",
		},
		{
			name: "version gap",
			fsys: fstest.MapFS{
				"migrations/0001_first.sql": {Data: []byte("SELECT 1;")},
				"migrations/0003_third.sql": {Data: []byte("SELECT 3;")},
			},
			wantErr: "version gap",
		},
		{
			name: "empty SQL",
			fsys: fstest.MapFS{
				"migrations/0001_first.sql": {Data: []byte(" \n\t")},
			},
			wantErr: "SQL is empty",
		},
		{
			name: "invalid UTF-8 SQL",
			fsys: fstest.MapFS{
				"migrations/0001_first.sql": {Data: []byte{0xff}},
			},
			wantErr: "valid UTF-8",
		},
		{
			name: "NUL in SQL",
			fsys: fstest.MapFS{
				"migrations/0001_first.sql": {Data: []byte("SELECT\x00 1;")},
			},
			wantErr: "without NUL bytes",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadMigrations(tt.fsys)
			if err == nil {
				t.Fatal("loadMigrations succeeded, want rejection")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("loadMigrations error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidateMigrationSetRejectsChangedSQL(t *testing.T) {
	candidate := testMigration(1, "baseline", "SELECT 1;")
	candidate.sql = "SELECT 2;"

	err := validateMigrationSet([]migration{candidate})
	if err == nil {
		t.Fatal("validateMigrationSet succeeded after SQL changed without checksum update")
	}
	if !strings.Contains(err.Error(), "checksum does not match SQL") {
		t.Fatalf("validateMigrationSet error = %q, want checksum mismatch", err)
	}
}

func TestValidateAppliedMigrationsRejectsInvalidHistory(t *testing.T) {
	migrations := []migration{
		testMigration(1, "baseline", "SELECT 1;"),
		testMigration(2, "add_usage", "SELECT 2;"),
	}
	checksum1 := append([]byte(nil), migrations[0].checksum[:]...)
	checksum2 := append([]byte(nil), migrations[1].checksum[:]...)

	validHistories := []struct {
		name    string
		applied []appliedMigration
	}{
		{name: "empty"},
		{name: "valid prefix", applied: []appliedMigration{{version: 1, name: "baseline", checksum: checksum1}}},
		{name: "complete", applied: []appliedMigration{
			{version: 1, name: "baseline", checksum: checksum1},
			{version: 2, name: "add_usage", checksum: checksum2},
		}},
	}
	for _, tt := range validHistories {
		t.Run(tt.name, func(t *testing.T) {
			if err := validateAppliedMigrations(migrations, tt.applied); err != nil {
				t.Fatalf("validateAppliedMigrations rejected valid history: %v", err)
			}
		})
	}

	invalidHistories := []struct {
		name    string
		applied []appliedMigration
		wantErr string
	}{
		{
			name:    "starts after version one",
			applied: []appliedMigration{{version: 2, name: "add_usage", checksum: checksum2}},
			wantErr: "history gap",
		},
		{
			name: "gap in applied versions",
			applied: []appliedMigration{
				{version: 1, name: "baseline", checksum: checksum1},
				{version: 3, name: "add_usage", checksum: checksum2},
			},
			wantErr: "history gap",
		},
		{
			name: "duplicate applied version",
			applied: []appliedMigration{
				{version: 1, name: "baseline", checksum: checksum1},
				{version: 1, name: "add_usage", checksum: checksum2},
			},
			wantErr: "duplicate applied version",
		},
		{
			name: "duplicate applied name",
			applied: []appliedMigration{
				{version: 1, name: "baseline", checksum: checksum1},
				{version: 2, name: "baseline", checksum: checksum2},
			},
			wantErr: "duplicate applied name",
		},
		{
			name:    "changed name",
			applied: []appliedMigration{{version: 1, name: "renamed", checksum: checksum1}},
			wantErr: "name differs",
		},
		{
			name:    "changed checksum",
			applied: []appliedMigration{{version: 1, name: "baseline", checksum: make([]byte, sha256.Size)}},
			wantErr: "checksum differs",
		},
		{
			name:    "truncated checksum",
			applied: []appliedMigration{{version: 1, name: "baseline", checksum: checksum1[:sha256.Size-1]}},
			wantErr: "checksum differs",
		},
		{
			name: "history newer than binary",
			applied: []appliedMigration{
				{version: 1, name: "baseline", checksum: checksum1},
				{version: 2, name: "add_usage", checksum: checksum2},
				{version: 3, name: "future", checksum: make([]byte, sha256.Size)},
			},
			wantErr: "no embedded migration",
		},
	}
	for _, tt := range invalidHistories {
		t.Run(tt.name, func(t *testing.T) {
			err := validateAppliedMigrations(migrations, tt.applied)
			if err == nil {
				t.Fatal("validateAppliedMigrations succeeded, want rejection")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("validateAppliedMigrations error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestRunMigrationsPostgresFreshSchema(t *testing.T) {
	pool := openMigrationTestPool(t)
	ctx := context.Background()

	if err := RunMigrations(ctx, pool); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}

	assertMigrationTablesExist(t, pool)
	assertMigrationHistoryColumns(t, pool)
	assertEmbeddedMigrationHistory(t, pool)
}

func TestRunMigrationsPostgresSessionAuthoritySchema(t *testing.T) {
	pool := openMigrationTestPool(t)
	ctx := context.Background()
	if err := RunMigrations(ctx, pool); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}

	const userID = "00000000-0000-0000-0000-000000000102"
	var sessionVersion int64
	var securityChangedAt time.Time
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (id, email, username, password_hash)
		VALUES ($1, 'migration-new@example.com', 'migration_new', 'sentinel-hash')
		RETURNING session_version, security_changed_at`, userID).Scan(&sessionVersion, &securityChangedAt); err != nil {
		t.Fatalf("insert user with authority defaults: %v", err)
	}
	if sessionVersion != 1 {
		t.Errorf("default session_version = %d, want 1", sessionVersion)
	}
	if securityChangedAt.IsZero() {
		t.Error("default security_changed_at is zero")
	}

	type columnDefinition struct {
		dataType string
		nullable string
	}
	wantColumns := map[string]columnDefinition{
		"session_version":     {dataType: "bigint", nullable: "NO"},
		"security_changed_at": {dataType: "timestamp with time zone", nullable: "NO"},
	}
	rows, err := pool.Query(ctx, `
		SELECT column_name, data_type, is_nullable
		FROM information_schema.columns
		WHERE table_schema = current_schema()
		  AND table_name = 'users'
		  AND column_name IN ('session_version', 'security_changed_at')`)
	if err != nil {
		t.Fatalf("read user authority columns: %v", err)
	}
	seen := make(map[string]columnDefinition, len(wantColumns))
	for rows.Next() {
		var name string
		var definition columnDefinition
		if err := rows.Scan(&name, &definition.dataType, &definition.nullable); err != nil {
			rows.Close()
			t.Fatalf("scan user authority column: %v", err)
		}
		seen[name] = definition
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatalf("read user authority columns: %v", err)
	}
	rows.Close()
	if len(seen) != len(wantColumns) {
		t.Fatalf("user authority columns = %v, want %v", seen, wantColumns)
	}
	for name, want := range wantColumns {
		if got := seen[name]; got != want {
			t.Errorf("user authority column %s = %+v, want %+v", name, got, want)
		}
	}

	_, err = pool.Exec(ctx, `UPDATE users SET session_version = 0 WHERE id = $1`, userID)
	assertPostgresCheckViolation(t, err, "session_version > 0")
	if _, err := pool.Exec(ctx, `UPDATE users SET role = $2 WHERE id = $1`, userID, UserRoleModerator); err != nil {
		t.Fatalf("set moderator role: %v", err)
	}
	_, err = pool.Exec(ctx, `UPDATE users SET role = 'operator' WHERE id = $1`, userID)
	assertPostgresCheckViolation(t, err, "unknown user role")
}

func TestRunMigrationsPostgresCurrentSchemaBaseline(t *testing.T) {
	pool := openMigrationTestPool(t)
	ctx := context.Background()
	migrations := embeddedMigrationsForTest(t)
	if len(migrations) < 2 {
		t.Fatalf("embedded migration count = %d, want baseline and session authority migrations", len(migrations))
	}

	if _, err := pool.Exec(ctx, migrations[0].sql, pgx.QueryExecModeSimpleProtocol); err != nil {
		t.Fatalf("establish current schema without migration history: %v", err)
	}
	const userID = "00000000-0000-0000-0000-000000000101"
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (id, email, username, password_hash)
		VALUES ($1, 'migration-existing@example.com', 'migration_existing', 'sentinel-hash')`, userID); err != nil {
		t.Fatalf("insert existing user: %v", err)
	}

	if err := RunMigrations(ctx, pool); err != nil {
		t.Fatalf("RunMigrations on current schema: %v", err)
	}

	var passwordHash string
	var sessionVersion int64
	var securityChangedAt time.Time
	if err := pool.QueryRow(ctx, `SELECT password_hash, session_version, security_changed_at FROM users WHERE id = $1`, userID).Scan(&passwordHash, &sessionVersion, &securityChangedAt); err != nil {
		t.Fatalf("read existing user after baseline: %v", err)
	}
	if passwordHash != "sentinel-hash" {
		t.Fatalf("existing user password_hash = %q, want sentinel data preserved", passwordHash)
	}
	if sessionVersion != 1 {
		t.Errorf("backfilled session_version = %d, want 1", sessionVersion)
	}
	if securityChangedAt.IsZero() {
		t.Error("backfilled security_changed_at is zero")
	}
	assertMigrationTablesExist(t, pool)
	assertEmbeddedMigrationHistory(t, pool)
}

func TestRunMigrationsPostgresConcurrentStartup(t *testing.T) {
	pool := openMigrationTestPool(t)
	ctx := context.Background()

	const starters = 4
	start := make(chan struct{})
	results := make(chan error, starters)
	var ready sync.WaitGroup
	ready.Add(starters)
	for range starters {
		go func() {
			ready.Done()
			<-start
			results <- RunMigrations(ctx, pool)
		}()
	}
	ready.Wait()
	close(start)

	for i := range starters {
		if err := <-results; err != nil {
			t.Fatalf("concurrent RunMigrations call %d: %v", i, err)
		}
	}
	assertMigrationTablesExist(t, pool)
	assertEmbeddedMigrationHistory(t, pool)
}

func TestRunMigrationsPostgresRejectsChecksumMismatch(t *testing.T) {
	pool := openMigrationTestPool(t)
	ctx := context.Background()
	if err := RunMigrations(ctx, pool); err != nil {
		t.Fatalf("initial RunMigrations: %v", err)
	}

	wrongChecksum := make([]byte, sha256.Size)
	if _, err := pool.Exec(ctx, `UPDATE schema_migrations SET checksum = $1 WHERE version = 1`, wrongChecksum); err != nil {
		t.Fatalf("change recorded checksum: %v", err)
	}

	err := RunMigrations(ctx, pool)
	if err == nil {
		t.Fatal("RunMigrations succeeded with changed migration history checksum")
	}
	if !strings.Contains(err.Error(), "checksum differs") {
		t.Fatalf("RunMigrations error = %q, want checksum mismatch", err)
	}

	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatalf("count history after rejected startup: %v", err)
	}
	if want := len(embeddedMigrationsForTest(t)); count != want {
		t.Fatalf("history row count after rejected startup = %d, want %d", count, want)
	}
}

func TestRunMigrationsPostgresRollsBackFailingSQL(t *testing.T) {
	pool := openMigrationTestPool(t)
	ctx := context.Background()
	migrations := embeddedMigrationsForTest(t)
	failing := testMigration(int64(len(migrations)+1), "failing_sql", `
		CREATE TABLE migration_rollback_probe (id bigint PRIMARY KEY);
		INSERT INTO migration_rollback_probe (id) VALUES (1);
		INSERT INTO migration_table_that_does_not_exist (id) VALUES (1);
	`)

	err := runMigrations(ctx, pool, append(migrations, failing))
	if err == nil {
		t.Fatal("runMigrations succeeded with failing SQL")
	}

	var probeExists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('migration_rollback_probe') IS NOT NULL`).Scan(&probeExists); err != nil {
		t.Fatalf("check rollback probe table: %v", err)
	}
	if probeExists {
		t.Fatal("migration_rollback_probe exists after failed migration; partial SQL was not rolled back")
	}
	var versions []int64
	rows, err := pool.Query(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatalf("read history after failed migration: %v", err)
	}
	for rows.Next() {
		var version int64
		if err := rows.Scan(&version); err != nil {
			rows.Close()
			t.Fatalf("scan history after failed migration: %v", err)
		}
		versions = append(versions, version)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatalf("read history after failed migration: %v", err)
	}
	rows.Close()
	if len(versions) != len(migrations) {
		t.Fatalf("applied versions after failed migration = %v, want %d embedded versions", versions, len(migrations))
	}
	for index, version := range versions {
		if want := int64(index + 1); version != want {
			t.Errorf("applied version %d = %d, want %d", index, version, want)
		}
	}
	if err := RunMigrations(ctx, pool); err != nil {
		t.Fatalf("RunMigrations after rolled-back failure: %v", err)
	}
}

func testMigration(version int64, name, sql string) migration {
	contents := []byte(sql)
	return migration{
		version:  version,
		name:     name,
		filename: fmt.Sprintf("%04d_%s.sql", version, name),
		sql:      sql,
		checksum: sha256.Sum256(contents),
	}
}

func assertPostgresCheckViolation(t *testing.T, err error, operation string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s succeeded, want CHECK constraint rejection", operation)
	}
	var postgresError *pgconn.PgError
	if !errors.As(err, &postgresError) || postgresError.Code != "23514" {
		t.Fatalf("%s error = %v, want PostgreSQL CHECK violation", operation, err)
	}
}

func embeddedMigrationsForTest(t *testing.T) []migration {
	t.Helper()
	migrations, err := loadMigrations(migrationFiles)
	if err != nil {
		t.Fatalf("load embedded migrations: %v", err)
	}
	return migrations
}

var migrationTestSchemaSequence atomic.Uint64

func openMigrationTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	url := dbURL(t)
	adminPool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("open test database for schema management: %v", err)
	}
	if err := adminPool.Ping(ctx); err != nil {
		adminPool.Close()
		t.Fatalf("ping test database: %v", err)
	}

	schema := fmt.Sprintf("accounts_migration_test_%d_%d_%d", os.Getpid(), time.Now().UnixNano(), migrationTestSchemaSequence.Add(1))
	quotedSchema := pgx.Identifier{schema}.Sanitize()
	if _, err := adminPool.Exec(ctx, "CREATE SCHEMA "+quotedSchema); err != nil {
		adminPool.Close()
		t.Fatalf("create isolated schema %s: %v", schema, err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if _, err := adminPool.Exec(cleanupCtx, "DROP SCHEMA "+quotedSchema+" CASCADE"); err != nil {
			t.Errorf("drop isolated schema %s: %v", schema, err)
		}
		adminPool.Close()
	})

	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	if config.ConnConfig.RuntimeParams == nil {
		config.ConnConfig.RuntimeParams = make(map[string]string)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	config.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatalf("open isolated migration pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping isolated migration pool: %v", err)
	}
	return pool
}

func assertMigrationTablesExist(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	tables := []string{
		"schema_migrations",
		"users",
		"user_oauth_identities",
		"user_api_keys",
		"user_usage",
		"guest_usage",
		"telegram_identities",
		"telegram_link_codes",
		"telegram_callback_actions",
		"telegram_update_reservations",
		"usage_events",
		"audit_events",
		"runtime_tasks",
		"runtime_events",
	}
	for _, table := range tables {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists); err != nil {
			t.Fatalf("check table %s: %v", table, err)
		}
		if !exists {
			t.Errorf("expected table %s to exist after migrations", table)
		}
	}
}

func assertMigrationHistoryColumns(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	type columnDefinition struct {
		dataType string
		nullable string
	}
	want := map[string]columnDefinition{
		"version":    {dataType: "bigint", nullable: "NO"},
		"name":       {dataType: "text", nullable: "NO"},
		"checksum":   {dataType: "bytea", nullable: "NO"},
		"applied_at": {dataType: "timestamp with time zone", nullable: "NO"},
	}

	rows, err := pool.Query(context.Background(), `
		SELECT column_name, data_type, is_nullable
		FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'schema_migrations'`)
	if err != nil {
		t.Fatalf("read schema_migrations columns: %v", err)
	}
	defer rows.Close()

	seen := make(map[string]columnDefinition, len(want))
	for rows.Next() {
		var name string
		var definition columnDefinition
		if err := rows.Scan(&name, &definition.dataType, &definition.nullable); err != nil {
			t.Fatalf("scan schema_migrations column: %v", err)
		}
		seen[name] = definition
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read schema_migrations columns: %v", err)
	}
	if len(seen) != len(want) {
		t.Fatalf("schema_migrations columns = %v, want exactly %v", seen, want)
	}
	for name, wantDefinition := range want {
		if got := seen[name]; got != wantDefinition {
			t.Errorf("schema_migrations column %s = %+v, want %+v", name, got, wantDefinition)
		}
	}
}

func assertEmbeddedMigrationHistory(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	migrations := embeddedMigrationsForTest(t)
	rows, err := pool.Query(ctx, `SELECT version, name, checksum, applied_at FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatalf("read migration history: %v", err)
	}
	defer rows.Close()

	index := 0
	for rows.Next() {
		if index >= len(migrations) {
			t.Fatalf("migration history has more rows than embedded migrations")
		}
		var version int64
		var name string
		var checksum []byte
		var appliedAt time.Time
		if err := rows.Scan(&version, &name, &checksum, &appliedAt); err != nil {
			t.Fatalf("scan migration history row %d: %v", index, err)
		}
		want := migrations[index]
		if version != want.version || name != want.name || string(checksum) != string(want.checksum[:]) {
			t.Errorf("history row %d = (%d, %q, %x), want (%d, %q, %x)", index, version, name, checksum, want.version, want.name, want.checksum)
		}
		if appliedAt.IsZero() {
			t.Errorf("history row %d has zero applied_at", index)
		}
		index++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read migration history: %v", err)
	}
	if index != len(migrations) {
		t.Fatalf("migration history row count = %d, want %d", index, len(migrations))
	}
}
