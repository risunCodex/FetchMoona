package main

import (
	"testing"
	"time"

	config "fetchmoona/internal/config"
)

func TestNewServer(t *testing.T) {
	cfg := config.Config{
		HTTP:       config.HTTPConfig{Addr: ":0", ReadTimeout: time.Second, WriteTimeout: time.Second, IdleTimeout: time.Second},
		Extraction: config.ExtractionConfig{Timeout: time.Second},
		Cache:      config.CacheConfig{TTL: time.Minute},
		YTDLP:      config.YTDLPConfig{BinaryPath: "yt-dlp"},
		Logging:    config.LoggingConfig{Level: "info", Format: "json"},
	}

	server, logger, err := newServer(cfg)
	if err != nil {
		t.Fatalf("newServer() error = %v", err)
	}
	if server == nil || logger == nil {
		t.Fatal("expected server and logger")
	}
}
