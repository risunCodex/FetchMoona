package config

import (
	"testing"
	"time"
)

func validConfig() Config {
	return Config{
		HTTP:       HTTPConfig{Addr: ":8080", ReadTimeout: time.Second, WriteTimeout: time.Second, IdleTimeout: time.Second},
		Extraction: ExtractionConfig{Timeout: 30 * time.Second},
		Cache:      CacheConfig{TTL: time.Minute},
		Artifacts:  ArtifactConfig{TTL: time.Hour, MaxBytes: 1024},
		Security:   SecurityConfig{MaxDownloadBytes: 1024, MaxOutputBytes: 1024, MaxDuration: time.Hour},
		YTDLP:      YTDLPConfig{BinaryPath: "/usr/bin/yt-dlp"},
		Logging:    LoggingConfig{Level: "info", Format: "json"},
		Auth:       AuthConfig{WebSessionRateLimit: 10, WebSessionRateWindow: time.Minute},
	}
}

func TestValidate_Valid(t *testing.T) {
	if err := validate(validConfig()); err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
}

func TestValidate_HTTPAddr(t *testing.T) {
	cfg := validConfig()
	cfg.HTTP.Addr = "  "
	if err := validate(cfg); err == nil || err.Error() != "HTTP.Addr must not be empty" {
		t.Fatalf("unexpected: %v", err)
	}
}

func TestValidate_HTTPTimeouts(t *testing.T) {
	for _, tc := range []struct{ field string; fn func(*Config) }{
		{"ReadTimeout", func(c *Config) { c.HTTP.ReadTimeout = 0 }},
		{"WriteTimeout", func(c *Config) { c.HTTP.WriteTimeout = -1 }},
		{"IdleTimeout", func(c *Config) { c.HTTP.IdleTimeout = 0 }},
	} {
		cfg := validConfig()
		tc.fn(&cfg)
		if err := validate(cfg); err == nil {
			t.Fatalf("expected error for %s", tc.field)
		}
	}
}

func TestValidate_ExtractionTimeout(t *testing.T) {
	cfg := validConfig()
	cfg.Extraction.Timeout = 0
	if err := validate(cfg); err == nil {
		t.Fatal("expected error for Extraction.Timeout=0")
	}
	cfg.Extraction.Timeout = 5 * time.Minute
	if err := validate(cfg); err == nil {
		t.Fatal("expected error for Extraction.Timeout>=5m")
	}
}

func TestValidate_CacheTTL(t *testing.T) {
	cfg := validConfig()
	cfg.Cache.TTL = 0
	if err := validate(cfg); err == nil {
		t.Fatal("expected error for Cache.TTL=0")
	}
}

func TestValidate_ArtifactsTTL(t *testing.T) {
	cfg := validConfig()
	cfg.Artifacts.TTL = -1
	if err := validate(cfg); err == nil {
		t.Fatal("expected error for Artifacts.TTL<0")
	}
}

func TestValidate_ArtifactsMaxBytes(t *testing.T) {
	cfg := validConfig()
	cfg.Artifacts.MaxBytes = 0 // unset — should pass
	if err := validate(cfg); err != nil {
		t.Fatalf("MaxBytes=0 should be allowed: %v", err)
	}
	cfg.Artifacts.MaxBytes = -1
	if err := validate(cfg); err == nil {
		t.Fatal("expected error for Artifacts.MaxBytes=-1")
	}
}

func TestValidate_SecurityMaxDownloadBytes(t *testing.T) {
	cfg := validConfig()
	cfg.Security.MaxDownloadBytes = 0 // unset — should pass
	if err := validate(cfg); err != nil {
		t.Fatalf("MaxDownloadBytes=0 should be allowed: %v", err)
	}
	cfg.Security.MaxDownloadBytes = -1
	if err := validate(cfg); err == nil {
		t.Fatal("expected error for MaxDownloadBytes=-1")
	}
}

func TestValidate_SecurityMaxDuration(t *testing.T) {
	cfg := validConfig()
	cfg.Security.MaxDuration = 0
	if err := validate(cfg); err == nil {
		t.Fatal("expected error for MaxDuration=0")
	}
	cfg.Security.MaxDuration = 2 * time.Hour
	if err := validate(cfg); err == nil {
		t.Fatal("expected error for MaxDuration>=2h")
	}
}

func TestValidate_LogLevel(t *testing.T) {
	cfg := validConfig()
	cfg.Logging.Level = "verbose"
	if err := validate(cfg); err == nil {
		t.Fatal("expected error for invalid log level")
	}
}

func TestValidate_LogFormat(t *testing.T) {
	cfg := validConfig()
	cfg.Logging.Format = "xml"
	if err := validate(cfg); err == nil {
		t.Fatal("expected error for invalid log format")
	}
}
