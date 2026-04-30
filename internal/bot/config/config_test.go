package config

import "testing"

func TestLoadCapsTelegramUploadLimitAndDefaultsUserAgent(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "123456:abcdefghijklmnopqrstuvwxyzABCDE")
	t.Setenv("DATABASE_URL", "postgres://user:pass@localhost:5432/db")
	t.Setenv("BOT_MAX_FILE_SIZE_MB", "500")
	t.Setenv("BOT_USER_AGENT", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.MaxFileSize != 40*1024*1024 {
		t.Fatalf("MaxFileSize = %d, want %d", cfg.MaxFileSize, int64(40*1024*1024))
	}
	if cfg.BotUserAgent == "" {
		t.Fatal("BotUserAgent should not be empty")
	}
}

func TestLoadUsesConfiguredBotUserAgent(t *testing.T) {
	t.Setenv("BOT_USER_AGENT", "DownAriaBot-Test/2.0")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.BotUserAgent != "DownAriaBot-Test/2.0" {
		t.Fatalf("BotUserAgent = %q", cfg.BotUserAgent)
	}
}
