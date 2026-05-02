package api

import (
	"context"
	"net/url"
	"time"

	"fetchmoona/internal/api/middleware"
	"fetchmoona/internal/availability"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/media"
	"fetchmoona/internal/outbound"
	"fetchmoona/internal/storage"
	"fetchmoona/internal/usage"
)

type CacheStatsProvider interface{ Stats() extract.CacheStats }

type HealthOptions struct {
	Dependencies map[string]string
	Cache        CacheStatsProvider
	TempDir      string
	ActiveCount  func() int
	ActiveJobs   func() []*storage.Job
}

type SecurityOptions struct {
	Guard          URLGuard
	MaxOutputBytes int64
	ProxyMaxBytes  int64
}

// StatsStore is the minimal interface consumed by the router and handlers.
type StatsStore interface {
	recordVisit(visitorKey string)
	recordExtraction(amount int64)
	recordDownload(amount int64)
	snapshot() statsResponse
}

type RouterOptions struct {
	Health                     HealthOptions
	Security                   SecurityOptions
	Jobs                       JobService
	ArtifactStore              ArtifactStore
	OutboundClient             *outbound.Client
	Stats                      StatsStore
	Usage                      usage.UsageService
	Availability               availability.ServiceReader
	ReadyFn                    func() bool
	MediaLimiter               *middleware.RateLimiter
	JobLimiter                 *middleware.RateLimiter
	WebSharedSecret            string
	WebSignatureMaxAge         time.Duration
	ProxyResponseHeaderTimeout time.Duration
}

type ExtractService interface {
	Extract(ctx context.Context, rawURL string, opts extract.ExtractOptions) (*extract.Result, error)
}

type DownloadService interface {
	Download(ctx context.Context, req media.DownloadRequest, update func(storage.JobUpdate)) (*media.DownloadResult, error)
}

type ConvertService interface {
	Convert(ctx context.Context, req media.ConvertRequest) (*media.ConvertResult, error)
}

type MergeService interface {
	Merge(ctx context.Context, req media.MergeRequest, update func(storage.JobUpdate)) (*media.MergeResult, error)
}

type JobService interface {
	Create(jobType string, runner storage.JobRunner) (*storage.Job, error)
	Get(id string) (*storage.Job, error)
	Artifact(id string) (*storage.Job, *storage.Artifact, error)
	Cancel(ctx context.Context, id string) error
	ActiveCount() int
	ActiveJobs() []*storage.Job
}

type ArtifactStore interface {
	SaveFile(srcPath, filename, contentType string, size int64) (*storage.Artifact, error)
}

type URLGuard interface {
	Validate(ctx context.Context, rawURL string) (*url.URL, error)
	ValidateForPlatform(ctx context.Context, rawURL, platform string) (*url.URL, error)
}
