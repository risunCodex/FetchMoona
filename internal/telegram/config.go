// Package telegram provides a dedicated, security-hardened Telegram bot runtime.
package telegram

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	EnvironmentDevelopment = "development"
	EnvironmentProduction  = "production"
	defaultListenAddr      = "127.0.0.1:8082"
	defaultMaxBodyBytes    = int64(1 << 20)
)

// Config is the dedicated bot runtime configuration. It deliberately does not
// reuse the public API server configuration: Telegram has a separate trust
// boundary, listener, webhook secret, and body limit.
type Config struct {
	Environment     string
	BotToken        string
	WebhookURL      string
	WebhookSecret   string
	ListenAddr      string
	RedisURL        string
	MaxBodyBytes    int64
	ShutdownTimeout time.Duration
}

// WithDefaults applies safe runtime defaults without inferring an environment.
func (c Config) WithDefaults() Config {
	if c.ListenAddr == "" {
		c.ListenAddr = defaultListenAddr
	}
	if c.MaxBodyBytes == 0 {
		c.MaxBodyBytes = defaultMaxBodyBytes
	}
	if c.ShutdownTimeout <= 0 {
		c.ShutdownTimeout = 15 * time.Second
	}
	return c
}

// Validate rejects ambiguous environments and insecure transport choices.
// Polling is intentionally permitted only when development is explicitly set.
func (c Config) Validate() error {
	c = c.WithDefaults()
	if strings.TrimSpace(c.BotToken) == "" {
		return fmt.Errorf("telegram: TELEGRAM_BOT_TOKEN is required")
	}
	if c.MaxBodyBytes <= 0 || c.MaxBodyBytes > 4<<20 {
		return fmt.Errorf("telegram: TELEGRAM_MAX_BODY_BYTES must be between 1 and %d", 4<<20)
	}

	switch c.Environment {
	case EnvironmentDevelopment:
		if c.WebhookURL != "" || c.WebhookSecret != "" {
			return fmt.Errorf("telegram: webhooks are forbidden in development; polling is the only development mode")
		}
		return nil
	case EnvironmentProduction:
		if strings.TrimSpace(c.RedisURL) == "" {
			return fmt.Errorf("telegram: TELEGRAM_REDIS_URL is required in production")
		}
		if len(c.WebhookSecret) < 32 || len(c.WebhookSecret) > 256 || !isTelegramSecretToken(c.WebhookSecret) {
			return fmt.Errorf("telegram: TELEGRAM_WEBHOOK_SECRET must be 32 to 256 URL-safe bytes in production")
		}
		u, err := url.Parse(c.WebhookURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
			return fmt.Errorf("telegram: TELEGRAM_WEBHOOK_URL must be an absolute HTTPS URL without credentials or fragment")
		}
		return nil
	default:
		return fmt.Errorf("telegram: APP_ENV must explicitly be %q or %q", EnvironmentDevelopment, EnvironmentProduction)
	}
}

func isTelegramSecretToken(value string) bool {
	for i := range len(value) {
		c := value[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// IsDevelopment reports whether the only permitted polling environment is active.
func (c Config) IsDevelopment() bool {
	return c.Environment == EnvironmentDevelopment
}
