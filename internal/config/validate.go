package config

import (
	"fmt"
	"strings"
	"time"
)

func validate(cfg Config) error {
	if strings.TrimSpace(cfg.HTTP.Addr) == "" {
		return fmt.Errorf("HTTP.Addr must not be empty")
	}
	if cfg.HTTP.ReadTimeout <= 0 {
		return fmt.Errorf("HTTP.ReadTimeout must be > 0")
	}
	if cfg.HTTP.WriteTimeout <= 0 {
		return fmt.Errorf("HTTP.WriteTimeout must be > 0")
	}
	if cfg.HTTP.IdleTimeout <= 0 {
		return fmt.Errorf("HTTP.IdleTimeout must be > 0")
	}
	if cfg.Extraction.Timeout <= 0 || cfg.Extraction.Timeout >= 5*time.Minute {
		return fmt.Errorf("Extraction.Timeout must be > 0 and < 5 minutes")
	}
	if cfg.Cache.TTL <= 0 {
		return fmt.Errorf("Cache.TTL must be > 0")
	}
	if cfg.Artifacts.TTL <= 0 {
		return fmt.Errorf("Artifacts.TTL must be > 0")
	}
	if cfg.Artifacts.MaxBytes != 0 && cfg.Artifacts.MaxBytes <= 0 {
		return fmt.Errorf("Artifacts.MaxBytes must be > 0 if set")
	}
	if cfg.Security.MaxDownloadBytes != 0 && cfg.Security.MaxDownloadBytes <= 0 {
		return fmt.Errorf("Security.MaxDownloadBytes must be > 0 if set")
	}
	if cfg.Security.MaxDuration <= 0 || cfg.Security.MaxDuration >= 2*time.Hour {
		return fmt.Errorf("Security.MaxDuration must be > 0 and < 2 hours")
	}
	if cfg.Security.MaxOutputBytes <= 0 {
		return fmt.Errorf("Security.MaxOutputBytes must be > 0")
	}
	if cfg.Security.ProxyMaxBytes <= 0 {
		return fmt.Errorf("Security.ProxyMaxBytes must be > 0")
	}
	if strings.TrimSpace(cfg.YTDLP.BinaryPath) == "" {
		return fmt.Errorf("YTDLP.BinaryPath must not be empty")
	}
	if cfg.Logging.Level != "debug" && cfg.Logging.Level != "info" && cfg.Logging.Level != "warn" && cfg.Logging.Level != "error" {
		return fmt.Errorf("LOG_LEVEL must be one of debug, info, warn, error")
	}
	if cfg.Logging.Format != "json" && cfg.Logging.Format != "text" && cfg.Logging.Format != "pretty" && cfg.Logging.Format != "auto" {
		return fmt.Errorf("LOG_FORMAT must be one of json, text, pretty, auto")
	}
	if cfg.Outbound.MaxIdleConns <= 0 {
		return fmt.Errorf("Outbound.MaxIdleConns must be > 0")
	}
	if cfg.Outbound.MaxIdleConnsPerHost <= 0 {
		return fmt.Errorf("Outbound.MaxIdleConnsPerHost must be > 0")
	}
	if cfg.Outbound.MaxConnsPerHost <= 0 {
		return fmt.Errorf("Outbound.MaxConnsPerHost must be > 0")
	}
	if cfg.Outbound.IdleConnTimeout <= 0 {
		return fmt.Errorf("Outbound.IdleConnTimeout must be > 0")
	}
	if cfg.Outbound.ResponseHeaderTimeout <= 0 {
		return fmt.Errorf("Outbound.ResponseHeaderTimeout must be > 0")
	}
	if cfg.Media.WorkspaceTTL <= 0 {
		return fmt.Errorf("Media.WorkspaceTTL must be > 0")
	}
	if strings.TrimSpace(cfg.Auth.WebSharedSecret) == "" {
		return fmt.Errorf("WEB_SHARED_SECRET must not be empty")
	}
	if len(cfg.Auth.WebSharedSecret) < 32 {
		return fmt.Errorf("WEB_SHARED_SECRET must be at least 32 characters for adequate entropy")
	}
	if cfg.Auth.WebSignatureMaxAge <= 0 {
		return fmt.Errorf("WEB_SIGNATURE_MAX_AGE must be > 0")
	}
	return nil
}
