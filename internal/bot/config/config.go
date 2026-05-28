package config

import (
	"fmt"
	"net/url"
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

	BotUsername  string
	BotUserAgent string
	Env          string

	DatabaseURL string
	BotRedisURL string

	DownAriaURL   string
	FetchmoonaURL string
	FetchmoonaKey string
	WebhookURL    string
	WebhookSecret string

	MaxFileSize            int64
	WebhookMaxBytes        int64
	MaxConcurrentDownloads int
	DownloadTimeout        time.Duration
	SessionTTL             time.Duration
}

type DeliveryMode string

const (
	DeliveryModePolling DeliveryMode = "polling"
	DeliveryModeWebhook DeliveryMode = "webhook"
	telegramUploadLimit              = int64(40 * 1024 * 1024)
)

func Load() (*Config, error) {
	cfg := &Config{
		TelegramToken:     os.Getenv("TELEGRAM_BOT_TOKEN"),
		BotUsername:       normalizeUsername(os.Getenv("TELEGRAM_BOT_USERNAME")),
		BotUserAgent:      strings.TrimSpace(getEnvOrDefault("BOT_USER_AGENT", "DownAriaBot/1.0 (+https://t.me/downaria_bot)")),
		Env:               strings.TrimSpace(os.Getenv("ENV")),
		DatabaseURL:       os.Getenv("DATABASE_URL"),
		BotRedisURL:       strings.TrimSpace(os.Getenv("BOT_REDIS_URL")),
		DownAriaURL:       strings.TrimSpace(getEnvOrDefault("DOWNARIA_WEB_URL", "https://downaria.vercel.app")),
		FetchmoonaURL:     getEnvOrDefault("FETCHMOONA_API_URL", "http://localhost:8080/api/v1"),
		FetchmoonaKey:     os.Getenv("FETCHMOONA_API_KEY"),
		WebhookURL:        strings.TrimSpace(os.Getenv("TELEGRAM_WEBHOOK_URL")),
		WebhookSecret:     strings.TrimSpace(os.Getenv("TELEGRAM_WEBHOOK_SECRET")),
		MaxFileSize:       clampTelegramUploadLimit(getEnvInt64("BOT_MAX_FILE_SIZE_MB", 40) * 1024 * 1024),
		WebhookMaxBytes:        getEnvInt64("TELEGRAM_WEBHOOK_MAX_BYTES", 5*1024*1024),
		MaxConcurrentDownloads: getEnvInt("BOT_MAX_CONCURRENT_DOWNLOADS", 5),
		DownloadTimeout:        getEnvDuration("BOT_DOWNLOAD_TIMEOUT", 300*time.Second),
		SessionTTL:             getEnvDuration("BOT_SESSION_TTL", 30*time.Minute),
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
	// BOT_REDIS_URL is optional; bot will use in-memory fallback if not set.
	if c.DeliveryMode() == DeliveryModeWebhook {
		if c.WebhookURL == "" {
			return fmt.Errorf("TELEGRAM_WEBHOOK_URL is required for webhook bot runtime")
		}
		if _, err := url.ParseRequestURI(c.WebhookURL); err != nil {
			return fmt.Errorf("TELEGRAM_WEBHOOK_URL is invalid: %w", err)
		}
	}
	if c.WebhookMaxBytes <= 0 {
		return fmt.Errorf("TELEGRAM_WEBHOOK_MAX_BYTES must be > 0")
	}
	return nil
}

func (c *Config) DeliveryMode() DeliveryMode {
	if c.WebhookURL != "" && isProductionLike(c.Env) {
		return DeliveryModeWebhook
	}
	return DeliveryModePolling
}

func (c *Config) WebhookPath() string {
	if c.WebhookURL == "" {
		return "/webhook/telegram"
	}
	parsed, err := url.Parse(c.WebhookURL)
	if err != nil || parsed.Path == "" {
		return "/webhook/telegram"
	}
	return parsed.Path
}

func isProductionLike(env string) bool {
	if strings.EqualFold(strings.TrimSpace(env), "production") {
		return true
	}
	return strings.TrimSpace(os.Getenv("RAILWAY_ENVIRONMENT")) != "" ||
		strings.TrimSpace(os.Getenv("RAILWAY_SERVICE_NAME")) != "" ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("RENDER")), "true") ||
		strings.TrimSpace(os.Getenv("RENDER_SERVICE_NAME")) != ""
}

func getEnvOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func clampTelegramUploadLimit(size int64) int64 {
	if size <= 0 {
		return telegramUploadLimit
	}
	if size > telegramUploadLimit {
		return telegramUploadLimit
	}
	return size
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

func getEnvInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if i, err := strconv.Atoi(v); err == nil {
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
