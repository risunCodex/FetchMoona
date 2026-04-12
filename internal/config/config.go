package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	HTTP       HTTPConfig
	Extraction ExtractionConfig
	Cache      CacheConfig
	Artifacts  ArtifactConfig
	Jobs       JobConfig
	Security   SecurityConfig
	YTDLP      YTDLPConfig
	Logging    LoggingConfig
	Outbound   OutboundConfig
	Auth       AuthConfig
}
type HTTPConfig struct {
	Addr                                   string
	ReadTimeout, WriteTimeout, IdleTimeout time.Duration
}
type ExtractionConfig struct{ Timeout time.Duration }
type CacheConfig struct {
	Dir string
	TTL time.Duration
}
type ArtifactConfig struct {
	Dir      string
	TTL      time.Duration
	MaxBytes int64
}
type JobConfig struct{ Dir string }
type SecurityConfig struct {
	MaxDownloadBytes int64
	MaxOutputBytes   int64
	MaxDuration      time.Duration
}
type YTDLPConfig struct{ BinaryPath string }
type LoggingConfig struct{ Level, Format string }
type OutboundConfig struct {
	BlockedCIDRs []string
}
type AuthConfig struct {
	APIKeysJSON          string
	JWTSecret            string
	WebBootstrapSecret   string
	WebSessionRateLimit  int
	WebSessionRateWindow time.Duration
	JWTIssuer            string
	JWTExpiry            time.Duration
	WebClientIDs         []string
	NonceTTL             time.Duration
	TimestampMaxAge      time.Duration
}

func LoadFromEnv() (Config, error) {
	cfg := Config{HTTP: HTTPConfig{Addr: httpAddrFromEnv(), ReadTimeout: durationOrDefault("HTTP_READ_TIMEOUT", 15*time.Second), WriteTimeout: durationOrDefault("HTTP_WRITE_TIMEOUT", 5*time.Minute), IdleTimeout: durationOrDefault("HTTP_IDLE_TIMEOUT", 60*time.Second)}, Extraction: ExtractionConfig{Timeout: durationOrDefault("EXTRACT_TIMEOUT", 30*time.Second)}, Cache: CacheConfig{Dir: strings.TrimSpace(os.Getenv("EXTRACT_CACHE_DIR")), TTL: durationOrDefault("EXTRACT_CACHE_TTL", 10*time.Minute)}, Artifacts: ArtifactConfig{Dir: strings.TrimSpace(os.Getenv("ARTIFACT_DIR")), TTL: durationOrDefault("ARTIFACT_TTL", 30*time.Minute), MaxBytes: int64OrDefault("ARTIFACT_MAX_BYTES", 2<<30)}, Jobs: JobConfig{Dir: strings.TrimSpace(os.Getenv("JOB_DIR"))}, Security: SecurityConfig{MaxDownloadBytes: int64OrDefault("MAX_DOWNLOAD_BYTES", 512<<20), MaxOutputBytes: int64OrDefault("MAX_OUTPUT_BYTES", 512<<20), MaxDuration: durationOrDefault("MAX_MEDIA_DURATION", 2*time.Hour)}, YTDLP: YTDLPConfig{BinaryPath: envOrDefault("YTDLP_BINARY", "yt-dlp")}, Logging: LoggingConfig{Level: strings.ToLower(strings.TrimSpace(envOrDefault("LOG_LEVEL", "info"))), Format: strings.ToLower(strings.TrimSpace(envOrDefault("LOG_FORMAT", "json")))}, Outbound: OutboundConfig{BlockedCIDRs: csvEnv("OUTBOUND_BLOCKED_CIDRS")}, Auth: AuthConfig{APIKeysJSON: strings.TrimSpace(os.Getenv("API_KEYS_JSON")), JWTSecret: strings.TrimSpace(os.Getenv("JWT_SECRET")), WebBootstrapSecret: strings.TrimSpace(os.Getenv("WEB_BOOTSTRAP_SECRET")), WebSessionRateLimit: intOrDefault("WEB_SESSION_RATE_LIMIT", 20), WebSessionRateWindow: durationOrDefault("WEB_SESSION_RATE_WINDOW", time.Minute), JWTIssuer: envOrDefault("JWT_ISSUER", "fetchmoona"), JWTExpiry: durationOrDefault("JWT_EXPIRY", 1*time.Hour), WebClientIDs: csvEnv("WEB_CLIENT_IDS"), NonceTTL: durationOrDefault("NONCE_TTL", 5*time.Minute), TimestampMaxAge: durationOrDefault("TIMESTAMP_MAX_AGE", 5*time.Minute)}}
	if err := validate(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func validate(cfg Config) error {
	if strings.TrimSpace(cfg.HTTP.Addr) == "" || cfg.HTTP.ReadTimeout <= 0 || cfg.HTTP.WriteTimeout <= 0 || cfg.HTTP.IdleTimeout <= 0 || cfg.Extraction.Timeout <= 0 || cfg.Cache.TTL <= 0 || cfg.Artifacts.TTL <= 0 || cfg.Security.MaxDownloadBytes <= 0 || cfg.Security.MaxOutputBytes <= 0 || cfg.Security.MaxDuration <= 0 || strings.TrimSpace(cfg.YTDLP.BinaryPath) == "" {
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

func envOrDefault(key, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}

func httpAddrFromEnv() string {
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
func durationOrDefault(key string, fallback time.Duration) time.Duration {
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

func intOrDefault(key string, fallback int) int {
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

func int64OrDefault(key string, fallback int64) int64 {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err == nil {
		return int64(parsed)
	}
	var result int64
	_, err = fmt.Sscan(value, &result)
	if err != nil || result <= 0 {
		return 0
	}
	return result
}
