//go:build reset

package main

// resetquota: detects schema state, applies migration if needed, then
// truncates user_usage & guest_usage and flushes Telegram guest quota keys
// from Redis. Reads DATABASE_URL/TELEGRAM_REDIS_URL from .env.production.

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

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
	redisURL := strings.TrimSpace(os.Getenv("TELEGRAM_REDIS_URL"))
	if dbURL == "" || redisURL == "" {
		die("DATABASE_URL or TELEGRAM_REDIS_URL missing in %s", envPath)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		die("pgxpool: %v", err)
	}
	defer pool.Close()

	if err := ensureSchema(ctx, pool); err != nil {
		die("ensure schema: %v", err)
	}
	fmt.Println("✓ schema ready (user_usage + guest_usage present, old daily tables dropped)")

	for _, tbl := range []string{"user_usage", "guest_usage"} {
		tag, err := pool.Exec(ctx, "TRUNCATE TABLE "+tbl+" RESTART IDENTITY")
		if err != nil {
			die("truncate %s: %v", tbl, err)
		}
		fmt.Printf("✓ truncated %s (rows=%d)\n", tbl, tag.RowsAffected())
	}

	var identities int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM telegram_identities").Scan(&identities); err != nil {
		die("count telegram_identities: %v", err)
	}
	fmt.Printf("✓ telegram_identities left intact (rows=%d)\n", identities)

	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		die("redis parse: %v", err)
	}
	client := redis.NewClient(opts)
	defer client.Close()
	if err := client.Ping(ctx).Err(); err != nil {
		die("redis ping: %v", err)
	}
	pattern := "fetchmoona:telegram:guest-quota:*"
	var (
		cursor uint64
		deleted int
	)
	for {
		keys, next, err := client.Scan(ctx, cursor, pattern, 200).Result()
		if err != nil {
			die("redis scan: %v", err)
		}
		if len(keys) > 0 {
			n, err := client.Del(ctx, keys...).Result()
			if err != nil {
				die("redis del: %v", err)
			}
			deleted += int(n)
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	fmt.Printf("✓ redis guest quota keys deleted (count=%d)\n", deleted)

	for _, tbl := range []string{"user_usage", "guest_usage"} {
		var remaining int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+tbl).Scan(&remaining); err != nil {
			die("count %s: %v", tbl, err)
		}
		fmt.Printf("✓ %s rows after reset: %d\n", tbl, remaining)
	}
}

const ensureSchemaSQL = `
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

CREATE TABLE IF NOT EXISTS guest_usage (
    channel       TEXT NOT NULL CHECK (channel IN ('web', 'telegram', 'api')),
    identity_hash CHAR(64) NOT NULL CHECK (identity_hash ~ '^[0-9a-f]{64}$'),
    used          INTEGER NOT NULL DEFAULT 0 CHECK (used >= 0),
    window_start  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (channel, identity_hash)
);
`

func ensureSchema(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, ensureSchemaSQL)
	return err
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
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:eq])
		v := strings.TrimSpace(line[eq+1:])
		v = strings.Trim(v, "\"'")
		if _, ok := os.LookupEnv(k); !ok {
			_ = os.Setenv(k, v)
		}
	}
	return nil
}

func die(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "✗ "+format+"\n", args...)
	os.Exit(1)
}
