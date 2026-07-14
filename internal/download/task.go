package download

import (
	"os"
	"time"
)

// Status represents the lifecycle state of a download task.
type Status string

const (
	StatusQueued      Status = "queued"
	StatusDownloading Status = "downloading"
	StatusAssembling  Status = "assembling"
	StatusCompleted   Status = "completed"
	StatusFailed      Status = "failed"
	StatusCancelled   Status = "cancelled"
)

// IsTerminal reports whether the status is a final state.
func (s Status) IsTerminal() bool {
	switch s {
	case StatusCompleted, StatusFailed, StatusCancelled:
		return true
	default:
		return false
	}
}

// Task holds the observable state of a single download.
type Task struct {
	ID          string    `json:"id"`
	URL         string    `json:"-"`
	Status      Status    `json:"status"`
	TotalSize   int64     `json:"total_size,omitempty"`
	Downloaded  int64     `json:"downloaded"`
	ChunksTotal int       `json:"chunks_total"`
	ChunksDone  int       `json:"chunks_done"`
	OutputPath  string    `json:"output_path,omitempty"`
	Error       string    `json:"error,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	CompletedAt time.Time `json:"completed_at,omitempty"`
}

// Config tunes the behaviour of the download engine.
type Config struct {
	ChunkSize              int64             // bytes per chunk (default 2MB)
	Concurrency            int               // initial parallel chunk goroutines (default 4)
	MaxConcurrency         int               // max parallel after escalation (default 12)
	MaxConcurrentDownloads int               // server-wide max active downloads (default 20)
	MaxConcurrentPerIP     int               // max concurrent downloads per IP (default 3)
	QueueTimeout           time.Duration     // timeout for queue wait (default 10s)
	StaleTimeout           time.Duration     // abort if no data flows for this long (default 100s)
	MaxFileSize            int64             // reject downloads larger than this (default 892MB)
	OutputDir              string            // base directory for output files
	Filename               string            // optional explicit filename
	Headers                map[string]string // custom headers to send with download requests
	AudioURL               string            // if set, download + merge with video (auto-merge)
	AudioOnly              bool              // if true, convert downloaded source to audio format
	Format                 string            // target format for audio_only conversion (mp3, m4a, aac)
	MinDiskSpaceGB         int               // minimum free disk space in GB (default 5)
}

// DefaultConfig returns sensible download defaults.
func DefaultConfig() Config {
	return Config{
		ChunkSize:              2 * 1024 * 1024,
		Concurrency:            4,
		MaxConcurrency:         12,
		MaxConcurrentDownloads: 20,
		MaxConcurrentPerIP:     3,
		QueueTimeout:           10 * time.Second,
		StaleTimeout:           100 * time.Second,
		MaxFileSize:            892 * 1024 * 1024,
	}
}

// withDefaults fills any zero-valued fields from DefaultConfig.
func (c Config) withDefaults() Config {
	d := DefaultConfig()
	if c.ChunkSize <= 0 {
		c.ChunkSize = d.ChunkSize
	}
	if c.Concurrency <= 0 {
		c.Concurrency = d.Concurrency
	}
	if c.MaxConcurrency <= 0 {
		c.MaxConcurrency = d.MaxConcurrency
	}
	if c.MaxConcurrency < c.Concurrency {
		c.MaxConcurrency = c.Concurrency
	}
	if c.StaleTimeout <= 0 {
		c.StaleTimeout = d.StaleTimeout
	}
	if c.MaxFileSize <= 0 {
		c.MaxFileSize = d.MaxFileSize
	}
	if c.OutputDir == "" {
		c.OutputDir = os.TempDir()
	}
	return c
}
