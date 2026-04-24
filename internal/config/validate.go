package config

import (
	"fmt"
	"strings"
)

func validate(cfg Config) error {
	if strings.TrimSpace(cfg.HTTP.Addr) == "" ||
		cfg.HTTP.ReadTimeout <= 0 ||
		cfg.HTTP.WriteTimeout <= 0 ||
		cfg.HTTP.IdleTimeout <= 0 ||
		cfg.Extraction.Timeout <= 0 ||
		cfg.Cache.TTL <= 0 ||
		cfg.Artifacts.TTL <= 0 ||
		cfg.Security.MaxDownloadBytes <= 0 ||
		cfg.Security.MaxOutputBytes <= 0 ||
		cfg.Security.MaxDuration <= 0 ||
		strings.TrimSpace(cfg.YTDLP.BinaryPath) == "" {
		return fmt.Errorf("invalid config")
	}
	if cfg.Logging.Level != "debug" && cfg.Logging.Level != "info" && cfg.Logging.Level != "warn" && cfg.Logging.Level != "error" {
		return fmt.Errorf("LOG_LEVEL must be one of debug, info, warn, error")
	}
	if cfg.Logging.Format != "json" && cfg.Logging.Format != "text" && cfg.Logging.Format != "pretty" && cfg.Logging.Format != "auto" {
		return fmt.Errorf("LOG_FORMAT must be one of json, text, pretty, auto")
	}
	if cfg.Auth.WebSessionRateLimit < 0 || cfg.Auth.WebSessionRateWindow <= 0 {
		return fmt.Errorf("invalid web session rate limit config")
	}
	return nil
}
