package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestLoadDefaults(t *testing.T) {
	// Clear any env vars that might interfere
	keys := []string{
		"HOST", "PORT", "LOG_LEVEL", "LOG_FORMAT",
		"EXTRACT_TIMEOUT", "DOWNLOAD_STALE_TIMEOUT", "DOWNLOAD_CONCURRENCY",
		"RATE_LIMIT_RPM", "BODY_SIZE_LIMIT_MB", "SHUTDOWN_TIMEOUT",
		"TASK_TTL", "MAX_TRACKED_TASKS", "DOWNLOAD_DIR",
	}
	for _, k := range keys {
		os.Unsetenv(k)
	}

	cfg := Load()

	assert.Equal(t, "127.0.0.1", cfg.Host)
	assert.Equal(t, "8080", cfg.Port)
	assert.Equal(t, "info", cfg.LogLevel)
	assert.Equal(t, "pretty", cfg.LogFormat)
	assert.Equal(t, 60*time.Second, cfg.ExtractTimeout)
	assert.Equal(t, 100*time.Second, cfg.DownloadStaleTimeout)
	assert.Equal(t, 8, cfg.DownloadConcurrency)
	assert.Equal(t, 60, cfg.RateLimitRPM)
	assert.Equal(t, 10, cfg.BodySizeLimitMB)
	assert.Equal(t, 15*time.Second, cfg.ShutdownTimeout)
	assert.Equal(t, 30*time.Minute, cfg.TaskTTL)
	assert.Equal(t, 100, cfg.MaxTrackedTasks)
	assert.Equal(t, filepath.Join(os.TempDir(), "fetchmoona"), cfg.DownloadDir)
}

func TestLoadFromEnv(t *testing.T) {
	t.Setenv("HOST", "0.0.0.0")
	t.Setenv("PORT", "9090")
	t.Setenv("LOG_LEVEL", "debug")
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("EXTRACT_TIMEOUT", "30s")
	t.Setenv("DOWNLOAD_STALE_TIMEOUT", "2m")
	t.Setenv("DOWNLOAD_CONCURRENCY", "16")
	t.Setenv("RATE_LIMIT_RPM", "120")
	t.Setenv("BODY_SIZE_LIMIT_MB", "50")
	t.Setenv("SHUTDOWN_TIMEOUT", "30s")
	t.Setenv("TASK_TTL", "1h")
	t.Setenv("MAX_TRACKED_TASKS", "5000")
	t.Setenv("DOWNLOAD_DIR", "/tmp/custom")

	cfg := Load()

	assert.Equal(t, "0.0.0.0", cfg.Host)
	assert.Equal(t, "9090", cfg.Port)
	assert.Equal(t, "debug", cfg.LogLevel)
	assert.Equal(t, "json", cfg.LogFormat)
	assert.Equal(t, 30*time.Second, cfg.ExtractTimeout)
	assert.Equal(t, 2*time.Minute, cfg.DownloadStaleTimeout)
	assert.Equal(t, 16, cfg.DownloadConcurrency)
	assert.Equal(t, 120, cfg.RateLimitRPM)
	assert.Equal(t, 50, cfg.BodySizeLimitMB)
	assert.Equal(t, 30*time.Second, cfg.ShutdownTimeout)
	assert.Equal(t, 1*time.Hour, cfg.TaskTTL)
	assert.Equal(t, 5000, cfg.MaxTrackedTasks)
	assert.Equal(t, "/tmp/custom", cfg.DownloadDir)
}

func TestLoadReadsEnvWhenLocalOverrideIsMissing(t *testing.T) {
	t.Chdir(t.TempDir())
	assert.NoError(t, os.WriteFile(".env", []byte("HMAC_SECRET=from-standard-env\nPORT=8181\n"), 0o600))
	for _, key := range []string{"HMAC_SECRET", "PORT"} {
		t.Setenv(key, "")
		assert.NoError(t, os.Unsetenv(key))
	}

	cfg := Load()

	assert.Equal(t, "from-standard-env", cfg.HMACSecret)
	assert.Equal(t, "8181", cfg.Port)
}

func TestAddr(t *testing.T) {
	cfg := Config{Host: "192.168.1.1", Port: "3000"}
	assert.Equal(t, "192.168.1.1:3000", cfg.Addr())
}

// ---- Environment matrix ----

func TestValidateProductionDevPermitsEmptyRedis(t *testing.T) {
	cfg := Config{Environment: "development"}
	assert.NoError(t, cfg.ValidateProduction())
}

func TestValidateProductionRequiresRedis(t *testing.T) {
	cfg := Config{Environment: "production", HMACSecret: "secret"}
	err := cfg.ValidateProduction()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "REDIS_URL")
}

func TestValidateProductionRequiresHMAC(t *testing.T) {
	cfg := Config{Environment: "production", RedisURL: "redis://localhost:6379"}
	err := cfg.ValidateProduction()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "HMAC_SECRET")
}

func TestValidateProductionRequiresDatabaseWhenAccountsEnabled(t *testing.T) {
	cfg := Config{
		Environment:  "production",
		HMACSecret:   "secret",
		RedisURL:     "redis://localhost:6379",
		AccountsEnabled: true,
	}
	err := cfg.ValidateProduction()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "DATABASE_URL")
}

func TestValidateProductionRequiresTelemetryPepperWhenAccountsEnabled(t *testing.T) {
	cfg := Config{
		Environment:          "production",
		HMACSecret:           "secret",
		RedisURL:             "redis://localhost:6379",
		AccountsEnabled:      true,
		DatabaseURL:          "postgres://localhost:5432/db",
	}
	err := cfg.ValidateProduction()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "ACCOUNT_TELEMETRY_PEPPER")
}

func TestValidateProductionRequiresTelegramRedisWhenBotTokenSet(t *testing.T) {
	cfg := Config{
		Environment:      "production",
		HMACSecret:       "secret",
		RedisURL:         "redis://localhost:6379",
		TelegramBotToken: "123:abc",
	}
	err := cfg.ValidateProduction()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "TELEGRAM_REDIS_URL")
}

func TestValidateProductionPassesWithAllDeps(t *testing.T) {
	cfg := Config{
		Environment:             "production",
		HMACSecret:              "secret",
		RedisURL:                "redis://localhost:6379",
		AccountsEnabled:         true,
		DatabaseURL:             "postgres://localhost:5432/db",
		AccountTelemetryPepper:  "pepper",
		TelegramBotToken:        "123:abc",
		TelegramRedisURL:        "redis://localhost:6379/1",
	}
	assert.NoError(t, cfg.ValidateProduction())
}

func TestValidateProductionPassesMinimal(t *testing.T) {
	cfg := Config{
		Environment: "production",
		HMACSecret:  "secret",
		RedisURL:    "redis://localhost:6379",
	}
	assert.NoError(t, cfg.ValidateProduction())
}

func TestValidateAccountsRequiresDatabase(t *testing.T) {
	cfg := Config{AccountsEnabled: true}
	err := cfg.ValidateAccounts()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "DATABASE_URL")
}

func TestValidateAccountsRequiresPepper(t *testing.T) {
	cfg := Config{AccountsEnabled: true, DatabaseURL: "postgres://localhost:5432/db"}
	err := cfg.ValidateAccounts()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "ACCOUNT_TELEMETRY_PEPPER")
}

func TestValidateAccountsMinConnsGtMaxConns(t *testing.T) {
	cfg := Config{
		AccountsEnabled: true,
		DatabaseURL:     "postgres://localhost:5432/db",
		DatabaseMinConns: 10,
		DatabaseMaxConns: 5,
	}
	err := cfg.ValidateAccounts()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "DATABASE_MIN_CONNS")
}

func TestValidateAccountsPasses(t *testing.T) {
	cfg := Config{
		AccountsEnabled:        true,
		DatabaseURL:            "postgres://localhost:5432/db",
		AccountTelemetryPepper: "pepper",
	}
	assert.NoError(t, cfg.ValidateAccounts())
}

func TestIsProduction(t *testing.T) {
	assert.True(t, Config{Environment: "production"}.IsProduction())
	assert.False(t, Config{Environment: "development"}.IsProduction())
	assert.False(t, Config{}.IsProduction())
}

func TestIsDevelopment(t *testing.T) {
	assert.True(t, Config{Environment: "development"}.IsDevelopment())
	assert.False(t, Config{Environment: "production"}.IsDevelopment())
	assert.False(t, Config{}.IsDevelopment())
}

func TestRedisMinConnsExceedsMaxConns(t *testing.T) {
	cfg := Config{
		Environment:   "production",
		HMACSecret:    "secret",
		RedisURL:      "redis://localhost:6379",
		RedisMinConns: 10,
		RedisMaxConns: 5,
	}
	err := cfg.ValidateProduction()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "REDIS_MIN_CONNS")
}
