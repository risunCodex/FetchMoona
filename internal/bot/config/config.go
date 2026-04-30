package config

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var telegramTokenPattern = regexp.MustCompile(`^\d+:[A-Za-z0-9_-]{20,}$`)

type Config struct {
	TelegramToken  string
	AdminIDs       []int64
	AdminUsernames []string

	BotUsername string

	DatabaseURL   string
	RedisURL      string
	RedisPassword string

	FetchmoonaURL string
	FetchmoonaKey string

	MaxFileSize     int64
	DownloadTimeout time.Duration
	SessionTTL      time.Duration
}

func Load() (*Config, error) {
	cfg := &Config{
		TelegramToken:   os.Getenv("TELEGRAM_BOT_TOKEN"),
		BotUsername:     normalizeUsername(os.Getenv("TELEGRAM_BOT_USERNAME")),
		DatabaseURL:     os.Getenv("DATABASE_URL"),
		RedisURL:        os.Getenv("BOT_REDIS_URL"),
		RedisPassword:   os.Getenv("BOT_REDIS_PASSWORD"),
		FetchmoonaURL:   getEnvOrDefault("FETCHMOONA_API_URL", "http://localhost:8080/api/v1"),
		FetchmoonaKey:   os.Getenv("FETCHMOONA_API_KEY"),
		MaxFileSize:     getEnvInt64("BOT_MAX_FILE_SIZE_MB", 500) * 1024 * 1024,
		DownloadTimeout: getEnvDuration("BOT_DOWNLOAD_TIMEOUT", 300*time.Second),
		SessionTTL:      getEnvDuration("BOT_SESSION_TTL", 30*time.Minute),
	}

	adminIDsStr := os.Getenv("TELEGRAM_ADMIN_IDS")
	if adminIDsStr != "" {
		parts := strings.Split(adminIDsStr, ",")
		for _, part := range parts {
			if id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64); err == nil {
				cfg.AdminIDs = append(cfg.AdminIDs, id)
			}
		}
	}

	adminUsernamesStr := os.Getenv("TELEGRAM_ADMIN_USERNAME")
	if adminUsernamesStr != "" {
		for _, part := range strings.Split(adminUsernamesStr, ",") {
			if username := normalizeUsername(part); username != "" {
				cfg.AdminUsernames = append(cfg.AdminUsernames, username)
			}
		}
	}

	return cfg, nil
}

func (c *Config) IsAdmin(telegramID int64, username string) bool {
	for _, id := range c.AdminIDs {
		if id == telegramID {
			return true
		}
	}
	username = normalizeUsername(username)
	if username == "" {
		return false
	}
	for _, adminUsername := range c.AdminUsernames {
		if username == adminUsername {
			return true
		}
	}
	return false
}

func (c *Config) ValidateBotRuntime() error {
	token := strings.TrimSpace(c.TelegramToken)
	if token == "" {
		return fmt.Errorf("TELEGRAM_BOT_TOKEN is required")
	}
	lower := strings.ToLower(token)
	if strings.Contains(lower, "your-bot-token") || strings.Contains(lower, "botfather") {
		return fmt.Errorf("TELEGRAM_BOT_TOKEN still uses placeholder value")
	}
	if !telegramTokenPattern.MatchString(token) {
		return fmt.Errorf("TELEGRAM_BOT_TOKEN format is invalid")
	}
	if strings.TrimSpace(c.DatabaseURL) == "" {
		return fmt.Errorf("DATABASE_URL is required for telegram bot runtime")
	}
	return nil
}

func getEnvOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func normalizeUsername(username string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(username), "@"))
}

func getEnvInt64(key string, def int64) int64 {
	if v := os.Getenv(key); v != "" {
		if i, err := strconv.ParseInt(v, 10, 64); err == nil {
			return i
		}
	}
	return def
}

func getEnvDuration(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}
