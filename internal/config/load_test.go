package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoadFromEnv_DefaultMaxMediaDurationIsValid(t *testing.T) {
	t.Setenv("MAX_MEDIA_DURATION", "")

	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("expected default config to load, got error: %v", err)
	}

	if cfg.Security.MaxDuration != 119*time.Minute {
		t.Fatalf("max media duration = %v, want %v", cfg.Security.MaxDuration, 119*time.Minute)
	}
}

func TestLoadFromEnv_InvalidDurationReportsKey(t *testing.T) {
	t.Setenv("MAX_MEDIA_DURATION", "not-a-duration")

	_, err := LoadFromEnv()
	if err == nil {
		t.Fatal("expected error for invalid MAX_MEDIA_DURATION")
	}

	if !strings.Contains(err.Error(), "MAX_MEDIA_DURATION") {
		t.Fatalf("expected env key in error, got: %v", err)
	}
}

func TestLoadFromEnv_InvalidIntegerReportsKey(t *testing.T) {
	t.Setenv("WEB_SESSION_RATE_LIMIT", "abc")

	_, err := LoadFromEnv()
	if err == nil {
		t.Fatal("expected error for invalid WEB_SESSION_RATE_LIMIT")
	}

	if !strings.Contains(err.Error(), "WEB_SESSION_RATE_LIMIT") {
		t.Fatalf("expected env key in error, got: %v", err)
	}
}
