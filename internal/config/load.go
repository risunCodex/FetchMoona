package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

func LoadFromEnv() (Config, error) {
	cfg := Config{
		HTTP: loadHTTPConfig(),
		Extraction: ExtractionConfig{
			Timeout: durationEnvOrDefault("EXTRACT_TIMEOUT", 30*time.Second),
		},
		Cache: CacheConfig{
			Dir: strings.TrimSpace(os.Getenv("EXTRACT_CACHE_DIR")),
			TTL: durationEnvOrDefault("EXTRACT_CACHE_TTL", 10*time.Minute),
		},
		Artifacts: ArtifactConfig{
			Dir:      strings.TrimSpace(os.Getenv("ARTIFACT_DIR")),
			TTL:      durationEnvOrDefault("ARTIFACT_TTL", 30*time.Minute),
			MaxBytes: bytesEnvOrDefault("ARTIFACT_MAX_BYTES", 2<<30),
		},
		Jobs: JobConfig{
			Dir:     strings.TrimSpace(os.Getenv("JOB_DIR")),
			Timeout: durationEnvOrDefault("JOB_TIMEOUT", 30*time.Minute),
		},
		Security: SecurityConfig{
			MaxDownloadBytes: bytesEnvOrDefault("MAX_DOWNLOAD_BYTES", 512<<20),
			MaxOutputBytes:   bytesEnvOrDefault("MAX_OUTPUT_BYTES", 512<<20),
			MaxDuration:      durationEnvOrDefault("MAX_MEDIA_DURATION", 2*time.Hour),
		},
		YTDLP: YTDLPConfig{
			BinaryPath: stringEnvOrDefault("YTDLP_BINARY", "yt-dlp"),
		},
		Logging: LoggingConfig{
			Level:  strings.ToLower(strings.TrimSpace(stringEnvOrDefault("LOG_LEVEL", "info"))),
			Format: strings.ToLower(strings.TrimSpace(stringEnvOrDefault("LOG_FORMAT", "json"))),
		},
		Outbound: OutboundConfig{
			BlockedCIDRs: csvEnv("OUTBOUND_BLOCKED_CIDRS"),
		},
		Auth: loadAuthConfig(),
	}
	if err := validate(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func loadHTTPConfig() HTTPConfig {
	return HTTPConfig{
		Addr:         loadListenAddr(),
		ReadTimeout:  durationEnvOrDefault("HTTP_READ_TIMEOUT", 15*time.Second),
		WriteTimeout: durationEnvOrDefault("HTTP_WRITE_TIMEOUT", 5*time.Minute),
		IdleTimeout:  durationEnvOrDefault("HTTP_IDLE_TIMEOUT", 60*time.Second),
	}
}

func loadAuthConfig() AuthConfig {
	return AuthConfig{
		APIKeysJSON:          strings.TrimSpace(os.Getenv("API_KEYS_JSON")),
		JWTSecret:            strings.TrimSpace(os.Getenv("JWT_SECRET")),
		WebBootstrapSecret:   strings.TrimSpace(os.Getenv("WEB_BOOTSTRAP_SECRET")),
		WebSessionRateLimit:  intEnvOrDefault("WEB_SESSION_RATE_LIMIT", 20),
		WebSessionRateWindow: durationEnvOrDefault("WEB_SESSION_RATE_WINDOW", time.Minute),
		JWTIssuer:            stringEnvOrDefault("JWT_ISSUER", "fetchmoona"),
		JWTExpiry:            durationEnvOrDefault("JWT_EXPIRY", 15*time.Minute),
		WebClientIDs:         csvEnv("WEB_CLIENT_IDS"),
		NonceTTL:             durationEnvOrDefault("NONCE_TTL", 5*time.Minute),
		TimestampMaxAge:      durationEnvOrDefault("TIMESTAMP_MAX_AGE", 5*time.Minute),
	}
}

func stringEnvOrDefault(key, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}

func loadListenAddr() string {
	if addr := strings.TrimSpace(os.Getenv("ADDR")); addr != "" {
		return addr
	}
	if port := strings.TrimSpace(os.Getenv("PORT")); port != "" {
		if strings.Contains(port, ":") {
			return port
		}
		return ":" + port
	}
	return ":8080"
}

func durationEnvOrDefault(key string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return 0
	}
	return parsed
}

func intEnvOrDefault(key string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return -1
	}
	return parsed
}

func csvEnv(key string) []string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	items := make([]string, 0, len(parts))
	for _, part := range parts {
		item := strings.TrimSpace(part)
		if item != "" {
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		return nil
	}
	return items
}

func bytesEnvOrDefault(key string, fallback int64) int64 {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	var result int64
	_, err := fmt.Sscan(value, &result)
	if err != nil || result <= 0 {
		return 0
	}
	return result
}
