package config

import "time"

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
	Media      MediaConfig
	Auth       AuthConfig
	Usage      UsageConfig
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

type JobConfig struct {
	Dir     string
	Timeout time.Duration
}

type SecurityConfig struct {
	MaxDownloadBytes int64
	MaxOutputBytes   int64
	ProxyMaxBytes    int64
	MaxDuration      time.Duration
	RequireAPIKey    bool
}

type YTDLPConfig struct{ BinaryPath string }

type MediaConfig struct {
	WorkspaceTTL              time.Duration
	DownloadConcurrency       uint
	DownloadConcurrencySocial uint
}

type LoggingConfig struct{ Level, Format string }

type OutboundConfig struct {
	BlockedCIDRs          []string
	MaxIdleConns          int
	MaxIdleConnsPerHost   int
	MaxConnsPerHost       int
	IdleConnTimeout       time.Duration
	ResponseHeaderTimeout time.Duration
}

type AuthConfig struct {
	WebSharedSecret    string
	WebSignatureMaxAge time.Duration
}

type UsageConfig struct {
	PostgresDSN string
}
