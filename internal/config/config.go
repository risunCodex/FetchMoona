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
	MaxFileSizeMB          int
	RateLimitRPM           int
	BodySizeLimitMB        int
	ShutdownTimeout        time.Duration
	TaskTTL                time.Duration
	MaxTrackedTasks        int
	DownloadDir            string

	// Security: API authentication
	APIKey        string        // Required API key for client requests (X-API-Key header)
	HMACSecret    string        // Secret for HMAC-SHA256 request signing
	AllowedOrigin string        // Allowed CORS origin (empty = loopback only)
	HMACMaxAge    time.Duration // Max age for HMAC timestamp (anti-replay)
}

func Load() Config {
	// Load .env.local first (overrides), then .env (defaults).
	// Errors are logged at debug level — missing env files are not fatal.
	if err := godotenv.Load(".env.local", ".env"); err != nil {
		slog.Debug("env file load skipped or failed", "error", err)
	}

	return Config{
		Host:                   envOr("HOST", "127.0.0.1"),
		Port:                   envOr("PORT", "8080"),
		LogLevel:               envOr("LOG_LEVEL", "info"),
		LogFormat:              envOr("LOG_FORMAT", "pretty"),
		ExtractTimeout:         envDuration("EXTRACT_TIMEOUT", 60*time.Second),
		DownloadStaleTimeout:   envDuration("DOWNLOAD_STALE_TIMEOUT", 100*time.Second),
		DownloadConcurrency:    envIntClamped("DOWNLOAD_CONCURRENCY", 8, 1, 64),
		MaxConcurrentDownloads: envIntClamped("MAX_CONCURRENT_DOWNLOADS", 6, 1, 50),
		MaxFileSizeMB:          envIntClamped("MAX_FILE_SIZE_MB", 892, 0, 10240),
		RateLimitRPM:           envIntClamped("RATE_LIMIT_RPM", 60, 0, 1000),
		BodySizeLimitMB:        envIntClamped("BODY_SIZE_LIMIT_MB", 10, 1, 100),
		ShutdownTimeout:        envDuration("SHUTDOWN_TIMEOUT", 15*time.Second),
		TaskTTL:                envDuration("TASK_TTL", 30*time.Minute),
		MaxTrackedTasks:        envIntClamped("MAX_TRACKED_TASKS", 100, 10, 10000),
		DownloadDir:            envOr("DOWNLOAD_DIR", filepath.Join(os.TempDir(), "fetchmoona")),

		// Security (set via env; both empty disables client auth — dev only)
		APIKey:        envOr("API_KEY", ""),
		HMACSecret:    envOr("HMAC_SECRET", ""),
		AllowedOrigin: envOr("ALLOWED_ORIGIN", ""),
		HMACMaxAge:    envDuration("HMAC_MAX_AGE", 5*time.Minute),
	}
}

func (c Config) Addr() string {
	return c.Host + ":" + c.Port
}

func (c Config) ValidateStartupSecurity() error {
	if c.APIKey != "" && c.HMACSecret != "" {
		return nil
	}
	if isLoopbackBind(c.Host) {
		return nil
	}
	return fmt.Errorf("API_KEY and HMAC_SECRET are required when HOST=%q is reachable beyond loopback", c.Host)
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
