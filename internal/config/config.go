package config

import (
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	Host                   string
	Port                   string
	LogLevel               string
	LogFormat              string
	ExtractTimeout         time.Duration
	DownloadStaleTimeout   time.Duration
	DownloadConcurrency    int
	MaxConcurrentDownloads int
	MaxConcurrentPerIP     int           // NEW: max concurrent downloads per IP
	DownloadQueueTimeout   time.Duration // NEW: timeout for queue wait
	MaxFileSizeMB          int
	RateLimitRPM           int
	BodySizeLimitMB        int
	ShutdownTimeout        time.Duration
	TaskTTL                time.Duration
	MaxTrackedTasks        int
	DownloadDir            string
	MinDiskSpaceGB         int // Minimum free disk space in GB before rejecting downloads (0 = disabled)

	// Canonical PostgreSQL account platform. Account flows must fail closed when enabled and unavailable.
	DatabaseURL               string
	DatabaseMaxConns          int
	DatabaseMinConns          int
	AccountsEnabled           bool
	AccountLinkCodeTTL        time.Duration
	AccountTelemetryPepper    string

	// Telegram runtime configuration. Detailed production validation lives in internal/telegram.
	Environment           string
	TelegramBotToken      string
	TelegramWebhookURL    string
	TelegramWebhookSecret string
	TelegramListenAddr    string
	TelegramRedisURL      string
	TelegramMaxBodyBytes  int64

	// Shared Redis for cross-replica ephemeral coordination. In production
	// this backs HMAC replay nonces, Telegram callback state, and guest
	// quota counters. Development may use in-memory implementations only
	// when explicit local configuration selects them.
	RedisURL      string
	RedisMaxConns int
	RedisMinConns int

	// Security: server-to-server HMAC request signing
	HMACSecret    string        // Secret for Nuxt-to-Go HMAC-SHA256 request signing
	AllowedOrigin string        // Allowed CORS origin (empty = loopback only)
	HMACMaxAge    time.Duration // Max age for HMAC timestamp (anti-replay)

	// HTTP Server Timeouts (slow loris protection)
	ReadHeaderTimeout time.Duration // Time to read request headers
	ReadTimeout       time.Duration // Time to read entire request
	WriteTimeout      time.Duration // Time to write response
	IdleTimeout       time.Duration // Time to wait for next request on keep-alive connection
}

func Load() Config {
	// Load only the standard local file. Existing process variables keep
	// precedence, so Railway/Docker configuration cannot be overwritten by disk.
	// Production never loads .env.production automatically.
	if err := godotenv.Load(".env"); err != nil && !os.IsNotExist(err) {
		slog.Debug(".env load failed", "error", err)
	}

	return Config{
		Host:                   envOr("HOST", "127.0.0.1"),
		Port:                   envOr("PORT", "8080"),
		LogLevel:               envOr("LOG_LEVEL", "info"),
		LogFormat:              envOr("LOG_FORMAT", "pretty"),
		ExtractTimeout:         envDuration("EXTRACT_TIMEOUT", 60*time.Second),
		DownloadStaleTimeout:   envDuration("DOWNLOAD_STALE_TIMEOUT", 100*time.Second),
		DownloadConcurrency:    envIntClamped("DOWNLOAD_CONCURRENCY", 8, 1, 64),
		MaxConcurrentDownloads: envIntClamped("MAX_CONCURRENT_DOWNLOADS", 20, 1, 100),
		MaxConcurrentPerIP:     envIntClamped("MAX_CONCURRENT_PER_IP", 3, 1, 20),
		DownloadQueueTimeout:   envDuration("DOWNLOAD_QUEUE_TIMEOUT", 10*time.Second),
		MaxFileSizeMB:          envIntClamped("MAX_FILE_SIZE_MB", 892, 0, 10240),
		RateLimitRPM:           envIntClamped("RATE_LIMIT_RPM", 60, 0, 1000),
		BodySizeLimitMB:        envIntClamped("BODY_SIZE_LIMIT_MB", 10, 1, 100),
		ShutdownTimeout:        envDuration("SHUTDOWN_TIMEOUT", 15*time.Second),
		TaskTTL:                envDuration("TASK_TTL", 30*time.Minute),
		MaxTrackedTasks:        envIntClamped("MAX_TRACKED_TASKS", 100, 10, 10000),
		DownloadDir:            envOr("DOWNLOAD_DIR", filepath.Join(os.TempDir(), "fetchmoona")),
		MinDiskSpaceGB:         envIntClamped("MIN_DISK_SPACE_GB", 0, 0, 1000),

		// Canonical PostgreSQL account platform.
		DatabaseURL:              envOr("DATABASE_URL", ""),
		DatabaseMaxConns:         envIntClamped("DATABASE_MAX_CONNS", 10, 1, 100),
		DatabaseMinConns:         envIntClamped("DATABASE_MIN_CONNS", 0, 0, 100),
		AccountsEnabled:          envBool("ACCOUNTS_ENABLED", false),
		AccountLinkCodeTTL:       envDuration("ACCOUNT_LINK_CODE_TTL", 10*time.Minute),
		AccountTelemetryPepper:   envOr("ACCOUNT_TELEMETRY_PEPPER", ""),

		// Telegram runtime configuration. APP_ENV intentionally has no default so
		// Telegram polling requires explicit development mode.
		Environment:           envOr("APP_ENV", ""),
		TelegramBotToken:      envOr("TELEGRAM_BOT_TOKEN", ""),
		TelegramWebhookURL:    envOr("TELEGRAM_WEBHOOK_URL", ""),
		TelegramWebhookSecret: envOr("TELEGRAM_WEBHOOK_SECRET", ""),
		TelegramListenAddr:    envOr("TELEGRAM_LISTEN_ADDR", "127.0.0.1:8082"),
		TelegramRedisURL:      envOr("TELEGRAM_REDIS_URL", ""),

		// Shared Redis for cross-replica ephemeral coordination.
		RedisURL:      envOr("REDIS_URL", ""),
		RedisMaxConns: envIntClamped("REDIS_MAX_CONNS", 10, 1, 100),
		RedisMinConns: envIntClamped("REDIS_MIN_CONNS", 0, 0, 100),
		TelegramMaxBodyBytes:  int64(envIntClamped("TELEGRAM_MAX_BODY_BYTES", 1048576, 1, 10485760)),

		// Security (HMAC is required when the server is reachable beyond loopback)
		HMACSecret:    envOr("HMAC_SECRET", ""),
		AllowedOrigin: envOr("ALLOWED_ORIGIN", ""),
		HMACMaxAge:    envDuration("HMAC_MAX_AGE", 5*time.Minute),

		// HTTP Server Timeouts (slow loris protection)
		ReadHeaderTimeout: envDuration("READ_HEADER_TIMEOUT", 10*time.Second),
		ReadTimeout:       envDuration("READ_TIMEOUT", 30*time.Second),
		WriteTimeout:      envDuration("WRITE_TIMEOUT", 60*time.Second),
		IdleTimeout:       envDuration("IDLE_TIMEOUT", 60*time.Second),
	}
}

func (c Config) Addr() string {
	return c.Host + ":" + c.Port
}

// ValidateAccounts rejects enabled account billing without the database and
// privacy secret required by the canonical PostgreSQL account platform.
func (c Config) ValidateAccounts() error {
	if !c.AccountsEnabled {
		return nil
	}
	if c.DatabaseURL == "" {
		return fmt.Errorf("DATABASE_URL is required when ACCOUNTS_ENABLED=true")
	}
	if c.DatabaseMinConns > c.DatabaseMaxConns {
		return fmt.Errorf("DATABASE_MIN_CONNS must not exceed DATABASE_MAX_CONNS")
	}
	if c.AccountTelemetryPepper == "" {
		return fmt.Errorf("ACCOUNT_TELEMETRY_PEPPER is required when ACCOUNTS_ENABLED=true")
	}
	return nil
}

func (c Config) ValidateStartupSecurity() error {
	if c.HMACSecret != "" || isLoopbackBind(c.Host) {
		return nil
	}
	return fmt.Errorf("HMAC_SECRET is required when HOST=%q is reachable beyond loopback", c.Host)
}

// IsProduction reports whether the configured environment is production.
func (c Config) IsProduction() bool {
	return c.Environment == "production"
}

// IsDevelopment reports whether the configured environment is development.
func (c Config) IsDevelopment() bool {
	return c.Environment == "development"
}

// ValidateProduction rejects contradictory or missing production values.
// Development is always permitted. Production requires:
//   - ACCOUNTS_ENABLED with DATABASE_URL when account mode is active
//   - HMAC_SECRET set
//   - REDIS_URL set (shared nonce, callback, guest state)
//   - Consistent bot configuration when Telegram token is present
func (c Config) ValidateProduction() error {
	if !c.IsProduction() {
		return nil
	}

	if c.AccountsEnabled {
		if c.DatabaseURL == "" {
			return fmt.Errorf("production: DATABASE_URL is required when ACCOUNTS_ENABLED=true")
		}
		if c.AccountTelemetryPepper == "" {
			return fmt.Errorf("production: ACCOUNT_TELEMETRY_PEPPER is required when ACCOUNTS_ENABLED=true")
		}
	}

	if c.HMACSecret == "" {
		return fmt.Errorf("production: HMAC_SECRET is required")
	}

	// Production requires shared Redis for multi-instance correctness.
	// HMAC replay nonces, Telegram callback ownership/replay, and guest
	// quota counters all depend on a shared atomic store across replicas.
	if c.RedisURL == "" {
		return fmt.Errorf("production: REDIS_URL is required for shared ephemeral state (nonces, callbacks, guest quota)")
	}

	if c.RedisMinConns > c.RedisMaxConns {
		return fmt.Errorf("production: REDIS_MIN_CONNS must not exceed REDIS_MAX_CONNS")
	}

	// Telegram bot-specific production checks.
	if c.TelegramBotToken != "" {
		if c.TelegramRedisURL == "" {
			return fmt.Errorf("production: TELEGRAM_REDIS_URL is required when TELEGRAM_BOT_TOKEN is configured")
		}
	}

	return nil
}

func isLoopbackBind(host string) bool {
	if host == "" || host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func envOr(key, defaultVal string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultVal
}

func envBool(key string, defaultVal bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return defaultVal
	}
	parsed, err := strconv.ParseBool(v)
	if err != nil {
		return defaultVal
	}
	return parsed
}

func envDuration(key string, defaultVal time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return defaultVal
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return defaultVal
	}
	return d
}

// envIntClamped parses an env var as int and clamps it to [min, max].
// Logs a warning if clamping occurs.
func envIntClamped(key string, defaultVal, min, max int) int {
	v := os.Getenv(key)
	if v == "" {
		return defaultVal
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return defaultVal
	}
	if n < min {
		slog.Warn("config: clamping env var to minimum",
			slog.String("key", key),
			slog.Int("value", n),
			slog.Int("min", min),
		)
		return min
	}
	if n > max {
		slog.Warn("config: clamping env var to maximum",
			slog.String("key", key),
			slog.Int("value", n),
			slog.Int("max", max),
		)
		return max
	}
	return n
}
