package main

import (
	"net/http"
	"testing"
	"time"

	config "fetchmoona/internal/config"
)

func TestClientIPFromRequestPrefersValidForwardedHeader(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "http://example.com", nil)
	req.Header.Set("X-Forwarded-For", "198.51.100.10, 203.0.113.5")
	req.RemoteAddr = "10.0.0.1:1234"

	if got := clientIPFromRequest(req); got != "198.51.100.10" {
		t.Fatalf("expected forwarded ip, got %q", got)
	}
}

func TestClientIPFromRequestIgnoresInvalidForwardedHeader(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "http://example.com", nil)
	req.Header.Set("X-Forwarded-For", "not-an-ip")
	req.Header.Set("X-Real-IP", "also-not-an-ip")
	req.RemoteAddr = "203.0.113.10:9000"

	if got := clientIPFromRequest(req); got != "203.0.113.10" {
		t.Fatalf("expected remote addr host, got %q", got)
	}
}

func TestFixedWindowLimiter(t *testing.T) {
	limiter := newFixedWindowLimiter(2, time.Minute)
	if limiter == nil {
		t.Fatal("expected limiter")
	}
	now := time.Now()
	if !limiter.Allow("ip:1.1.1.1", now) {
		t.Fatal("first request should pass")
	}
	if !limiter.Allow("ip:1.1.1.1", now) {
		t.Fatal("second request should pass")
	}
	if limiter.Allow("ip:1.1.1.1", now) {
		t.Fatal("third request should be rate limited")
	}
	if !limiter.Allow("ip:2.2.2.2", now) {
		t.Fatal("different key should pass")
	}
	if !limiter.Allow("ip:1.1.1.1", now.Add(2*time.Minute)) {
		t.Fatal("request after window reset should pass")
	}
}

func TestFixedWindowLimiterNilAndBlankKey(t *testing.T) {
	var limiter *fixedWindowLimiter
	if !limiter.Allow("", time.Now()) {
		t.Fatal("nil limiter should allow")
	}
}

func TestNewFixedWindowLimiterRejectsInvalidConfig(t *testing.T) {
	if limiter := newFixedWindowLimiter(0, time.Minute); limiter != nil {
		t.Fatal("expected nil limiter for zero limit")
	}
	if limiter := newFixedWindowLimiter(1, 0); limiter != nil {
		t.Fatal("expected nil limiter for zero window")
	}
}

func TestConstantTimeEquals(t *testing.T) {
	if !constantTimeEquals("secret", "secret") {
		t.Fatal("expected equal strings to match")
	}
	if constantTimeEquals("secret", "SECRET") {
		t.Fatal("expected different strings to fail")
	}
	if constantTimeEquals("", "secret") {
		t.Fatal("expected empty input to fail")
	}
}

func TestNormalizePrefix(t *testing.T) {
	cases := map[string]string{
		"":         "/",
		"api/web/": "/api/web",
		"api/v1":   "/api/v1",
		"/":        "/",
	}
	for input, want := range cases {
		if got := normalizePrefix(input); got != want {
			t.Fatalf("normalizePrefix(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestSessionErrorCode(t *testing.T) {
	if got := sessionErrorCode(nil); got != "session_creation_failed" {
		t.Fatalf("sessionErrorCode(nil) = %q", got)
	}
}

func TestNewServer(t *testing.T) {
	cfg := config.Config{
		HTTP:       config.HTTPConfig{Addr: ":0", ReadTimeout: time.Second, WriteTimeout: time.Second, IdleTimeout: time.Second},
		Extraction: config.ExtractionConfig{Timeout: time.Second},
		Cache:      config.CacheConfig{TTL: time.Minute},
		Artifacts:  config.ArtifactConfig{TTL: time.Minute, MaxBytes: 1 << 20},
		Security:   config.SecurityConfig{MaxDownloadBytes: 1 << 20, MaxOutputBytes: 1 << 20, MaxDuration: time.Minute},
		YTDLP:      config.YTDLPConfig{BinaryPath: "yt-dlp"},
		Logging:    config.LoggingConfig{Level: "info", Format: "json"},
	}

	d, err := buildDependencies(cfg)
	if err != nil {
		t.Fatalf("buildDependencies() error = %v", err)
	}
	server, err := newServer(cfg, d)
	if err != nil {
		t.Fatalf("newServer() error = %v", err)
	}
	if server == nil || d.logger == nil {
		t.Fatal("expected server and logger")
	}
}
