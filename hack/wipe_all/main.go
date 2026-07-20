//go:build wipeall

package main

// wipe_all: truncates every application table (users, identities, link codes,
// callback actions, audit/usage/runtime events, API keys, OAuth links,
// usage, guest usage) and flushes Telegram Redis keys.
//
// DESTRUCTIVE — requires explicit confirmation flags.
//
// Usage:
//   go run -tags=wipeall ./hack/wipe_all            # dry-run, prints counts only
//   go run -tags=wipeall ./hack/wipe_all --apply     # actually truncate
//
// Reads DATABASE_URL + REDIS_URL + TELEGRAM_REDIS_URL from .env.production.

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

func main() {
	root, _ := os.Getwd()
	envPath := os.Getenv("ENV_FILE")
	if envPath == "" {
		envPath = root + "/.env.production"
	}
	if err := loadEnvFile(envPath); err != nil {
		die("load env %s: %v", envPath, err)
	}

	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	redisURL := strings.TrimSpace(os.Getenv("REDIS_URL"))
	tgRedisURL := strings.TrimSpace(os.Getenv("TELEGRAM_REDIS_URL"))
	if redisURL == "" && tgRedisURL != "" {
		redisURL = tgRedisURL
	}
	if dbURL == "" {
		die("DATABASE_URL missing in %s", envPath)
	}
	if redisURL == "" {
		die("REDIS_URL or TELEGRAM_REDIS_URL missing in %s", envPath)
	}

	apply := false
	for _, arg := range os.Args[1:] {
		switch arg {
		case "--apply":
			apply = true
		case "-h", "--help":
			fmt.Println("wipe_all [--apply]    truncate all app tables + flush telegram redis keys")
			return
		default:
			die("unknown flag %q (use --apply to actually wipe)", arg)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		die("pgxpool: %v", err)
	}
	defer pool.Close()

	tables := []string{
		"usage_events",
		"audit_events",
		"runtime_events",
		"runtime_tasks",
		"telegram_callback_actions",
		"telegram_link_codes",
		"telegram_identities",
		"user_api_keys",
		"user_oauth_identities",
		"user_usage",
		"guest_usage",
		"users",
	}

	fmt.Println("▸ pre-wipe counts:")
	counts := map[string]int64{}
	for _, tbl := range tables {
		n, err := countRows(ctx, pool, tbl)
		if err != nil {
			die("count %s: %v", tbl, err)
		}
		counts[tbl] = n
		fmt.Printf("    %-32s %d\n", tbl, n)
	}

	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		die("redis parse: %v", err)
	}
	rdb := redis.NewClient(opts)
	defer rdb.Close()
	if err := rdb.Ping(ctx).Err(); err != nil {
		die("redis ping: %v", err)
	}

	fmt.Println("▸ redis key counts:")
	patterns := []string{
		"fetchmoona:telegram:guest-quota:*",
		"fetchmoona:telegram:callback:*",
	}
	redisCounts := map[string]int64{}
	for _, pat := range patterns {
		n, err := scanCount(ctx, rdb, pat)
		if err != nil {
			die("redis scan %s: %v", pat, err)
		}
		redisCounts[pat] = n
		fmt.Printf("    %-44s %d\n", pat, n)
	}

	totalRows := int64(0)
	for _, n := range counts {
		totalRows += n
	}
	totalRedis := int64(0)
	for _, n := range redisCounts {
		totalRedis += n
	}
	fmt.Printf("\nΣ postgres rows: %d\n", totalRows)
	fmt.Printf("Σ redis keys:    %d\n", totalRedis)

	if !apply {
		fmt.Println("\n⚠ DRY RUN — pass --apply to execute the wipe.")
		return
	}

	fmt.Println("\n▸ wiping inside a single transaction…")
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		die("begin tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, tbl := range tables {
		tag, err := tx.Exec(ctx, "TRUNCATE TABLE "+tbl+" RESTART IDENTITY CASCADE")
		if err != nil {
			die("truncate %s: %v", tbl, err)
		}
		fmt.Printf("    ✓ truncated %s (%d)\n", tbl, tag.RowsAffected())
	}
	if err := tx.Commit(ctx); err != nil {
		die("commit: %v", err)
	}

	fmt.Println("\n▸ flushing redis keys…")
	for _, pat := range patterns {
		n, err := scanDelete(ctx, rdb, pat)
		if err != nil {
			die("redis del %s: %v", pat, err)
		}
		fmt.Printf("    ✓ deleted %s (%d)\n", pat, n)
	}

	fmt.Println("\n✅ wipe complete — every table and key listed above is now empty.")
}

func countRows(ctx context.Context, pool *pgxpool.Pool, table string) (int64, error) {
	var n int64
	err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n)
	return n, err
}

func scanCount(ctx context.Context, rdb *redis.Client, pattern string) (int64, error) {
	var (
		cursor uint64
		total  int64
	)
	for {
		keys, next, err := rdb.Scan(ctx, cursor, pattern, 256).Result()
		if err != nil {
			return 0, err
		}
		total += int64(len(keys))
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return total, nil
}

func scanDelete(ctx context.Context, rdb *redis.Client, pattern string) (int64, error) {
	var (
		cursor uint64
		total  int64
	)
	for {
		keys, next, err := rdb.Scan(ctx, cursor, pattern, 256).Result()
		if err != nil {
			return 0, err
		}
		if len(keys) > 0 {
			n, err := rdb.Del(ctx, keys...).Result()
			if err != nil {
				return 0, err
			}
			total += n
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return total, nil
}

func loadEnvFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		val = strings.Trim(val, `"`)
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, val)
		}
	}
	return nil
}

func die(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "✗ "+format+"\n", args...)
	os.Exit(1)
}
