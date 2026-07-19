package downloader

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"fetchmoona/internal/browser"
	"fetchmoona/internal/downloader/engine"
)

// Principal is the authenticated, transport-neutral caller identity.
type Principal struct {
	AccountID string
	Channel   string
	ClientIP  string
	Plan      string
	Guest     bool
}

// AccountAccess is the quota and billing boundary consumed by Service.
type AccountAccess interface {
	Authorize(ctx context.Context, principal Principal, operation string) error
}

// Engine is the narrow execution-mechanics contract consumed by Service.
type Engine interface {
	Start(ctx context.Context, url string, override engine.Config, clientIP string) (string, error)
	GetTask(id string) (engine.Task, bool)
	Cancel(id string) error
	ResolvePath(baseName string) string
}

// ServiceConfig supplies the downloader capability dependencies.
type ServiceConfig struct {
	Accounts AccountAccess
	Registry *Registry
	Cache    *Cache
	Engine   Engine
	Browser  *browser.Client
}

// Service is the transport-neutral facade for extraction and media tasks.
type Service struct {
	accounts AccountAccess
	registry *Registry
	cache    *Cache
	engine   Engine
	browser  *browser.Client
	circuit  *CircuitBreaker
}

func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Registry == nil {
		return nil, fmt.Errorf("downloader: registry is required")
	}
	return &Service{accounts: cfg.Accounts, registry: cfg.Registry, cache: cfg.Cache, engine: cfg.Engine, browser: cfg.Browser, circuit: NewCircuitBreaker()}, nil
}

// ExtractRequest describes a media metadata extraction.
type ExtractRequest struct {
	URL    string
	Cookie string
}

func (s *Service) Extract(ctx context.Context, principal Principal, request ExtractRequest) (*Result, error) {
	if err := validateRemoteURL(request.URL); err != nil {
		return nil, err
	}
	extractor, ok := s.registry.Detect(request.URL)
	if !ok {
		return nil, Unsupported(request.URL)
	}
	platform := extractor.Platform()
	if err := s.circuit.Allow(platform); err != nil {
		return nil, Upstream("platform temporarily unavailable", err)
	}
	key := CacheKey(request.URL, request.Cookie)
	if s.cache != nil {
		if data := s.cache.Get(key); data != nil {
			var result Result
			if json.Unmarshal(data, &result) == nil && s.cachedMediaUsable(ctx, &result) {
				if strings.TrimSpace(result.SourceURL) == "" {
					result.SourceURL = strings.TrimSpace(request.URL)
				}
				if err := s.authorize(ctx, principal, "extract"); err != nil {
					return nil, err
				}
				s.circuit.RecordSuccess(platform)
				return &result, nil
			}
			s.cache.Evict(key)
		}
	}
	result, err := s.registry.Extract(ctx, request.URL)
	if err != nil {
		s.circuit.RecordFailure(platform)
		return nil, err
	}
	if result == nil || len(result.Media) == 0 {
		s.circuit.RecordFailure(platform)
		return nil, NoMedia()
	}
	if err := s.authorize(ctx, principal, "extract"); err != nil {
		return nil, err
	}
	s.enrichMedia(ctx, result)
	s.circuit.RecordSuccess(platform)
	if s.cache != nil {
		if data, marshalErr := json.Marshal(result); marshalErr == nil {
			s.cache.Set(key, data)
		}
	}
	return result, nil
}

// DownloadRequest describes an asynchronous media transfer.
type DownloadRequest struct {
	URL      string
	AudioURL string
	// SourceURL is the page URL that produced this media (from extract).
	// Used as outbound CDN Referer. Sanitized server-side; never a free client header bag.
	SourceURL   string
	Filename    string
	Concurrency int
	AudioOnly   bool
	Format      string
	Author      string
	Title       string
	Platform    string
	PostID      string
	Ext         string
}

// MergeRequest describes an asynchronous video/audio merge.
type MergeRequest struct {
	VideoURL  string
	AudioURL  string
	SourceURL string
	Format    string
	Filename  string
}

// ConvertRequest describes an asynchronous media conversion.
type ConvertRequest struct {
	URL       string
	SourceURL string
	Format    string
	AudioOnly bool
	Filename  string
}

// Task identifies an asynchronous engine operation.
type Task struct {
	TaskID string `json:"task_id"`
}

func (s *Service) Download(ctx context.Context, principal Principal, request DownloadRequest) (Task, error) {
	if s.engine == nil {
		return Task{}, fmt.Errorf("downloader: engine is required")
	}
	if err := validateRemoteURL(request.URL); err != nil {
		return Task{}, err
	}
	if request.AudioURL != "" {
		if err := validateRemoteURL(request.AudioURL); err != nil {
			return Task{}, BadRequest("invalid audio URL")
		}
	}
	sourceURL, err := normalizeSourceURL(request.SourceURL)
	if err != nil {
		return Task{}, err
	}
	filename := request.Filename
	if filename == "" && (request.Author != "" || request.Title != "" || request.PostID != "") {
		ext := request.Ext
		if ext == "" {
			ext = ExtOrDefault(request.URL, "mp4")
		}
		filename = BuildFilename(FilenameConfig{Author: request.Author, Title: request.Title, PostID: request.PostID, Platform: request.Platform, Ext: ext})
	}
	// Free-space floors: guest 1GB, authenticated/api/telegram 5GB.
	minDiskGB := 5
	if principal.Guest {
		minDiskGB = 1
	}
	id, err := s.engine.Start(ctx, request.URL, engine.Config{
		Filename:       filename,
		Concurrency:    request.Concurrency,
		Headers:        HeadersForSource(sourceURL),
		AudioURL:       request.AudioURL,
		AudioOnly:      request.AudioOnly,
		Format:         request.Format,
		MinDiskSpaceGB: minDiskGB,
	}, principal.ClientIP)
	return Task{TaskID: id}, err
}

func (s *Service) Merge(ctx context.Context, principal Principal, request MergeRequest) (Task, error) {
	if request.VideoURL == "" || request.AudioURL == "" {
		return Task{}, BadRequest("video URL and audio URL are required")
	}
	return s.Download(ctx, principal, DownloadRequest{URL: request.VideoURL, AudioURL: request.AudioURL, SourceURL: request.SourceURL, Filename: request.Filename, Format: request.Format})
}

func (s *Service) Convert(ctx context.Context, principal Principal, request ConvertRequest) (Task, error) {
	if strings.TrimSpace(request.Format) == "" {
		return Task{}, BadRequest("format is required")
	}
	return s.Download(ctx, principal, DownloadRequest{URL: request.URL, SourceURL: request.SourceURL, Filename: request.Filename, Format: request.Format, AudioOnly: request.AudioOnly})
}

// Artifact is a completed engine task and its resolved local path.
type Artifact struct {
	Task engine.Task
	Path string
}

// DownloadAndWait starts a download and waits until its artifact is ready.
func (s *Service) DownloadAndWait(ctx context.Context, principal Principal, request DownloadRequest) (Artifact, error) {
	started, err := s.Download(ctx, principal, request)
	if err != nil {
		return Artifact{}, err
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		task, found := s.Status(started.TaskID)
		if !found {
			return Artifact{}, fmt.Errorf("downloader: task disappeared")
		}
		switch task.Status {
		case engine.StatusCompleted:
			if task.OutputPath == "" {
				return Artifact{}, fmt.Errorf("downloader: completed task has no output")
			}
			return Artifact{Task: task, Path: s.ResolvePath(task.OutputPath)}, nil
		case engine.StatusFailed, engine.StatusCancelled:
			return Artifact{}, fmt.Errorf("downloader: task %s: %s", task.Status, task.Error)
		}
		select {
		case <-ctx.Done():
			return Artifact{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *Service) Status(id string) (engine.Task, bool) {
	if s.engine == nil {
		return engine.Task{}, false
	}
	return s.engine.GetTask(id)
}

func (s *Service) Cancel(id string) error {
	if s.engine == nil {
		return fmt.Errorf("downloader: engine is required")
	}
	return s.engine.Cancel(id)
}

func (s *Service) ResolvePath(baseName string) string {
	if s.engine == nil {
		return ""
	}
	return s.engine.ResolvePath(baseName)
}

func (s *Service) cachedMediaUsable(ctx context.Context, result *Result) bool {
	if s.browser == nil || len(result.Media) == 0 {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	probeOpts := ProbeOptsForSource(result.SourceURL)
	for _, item := range result.Media {
		if item.URL == "" {
			return false
		}
		probe, err := Probe(probeCtx, s.browser, item.URL, probeOpts...)
		if err != nil || (probe.StatusCode != 200 && probe.StatusCode != 206) {
			return false
		}
		if item.AudioURL != "" {
			probe, err = Probe(probeCtx, s.browser, item.AudioURL, probeOpts...)
			if err != nil || (probe.StatusCode != 200 && probe.StatusCode != 206) {
				return false
			}
		}
	}
	return true
}

func (s *Service) enrichMedia(ctx context.Context, result *Result) {
	probeOpts := ProbeOptsForSource(result.SourceURL)
	for i := range result.Media {
		item := &result.Media[i]
		if s.browser != nil && item.FileSize <= 0 {
			probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			probe, err := Probe(probeCtx, s.browser, item.URL, probeOpts...)
			cancel()
			if err == nil && probe.Size > 200 {
				item.FileSize = probe.Size
			}
		}
		postID := result.PostID
		if len(result.Media) > 1 {
			postID = fmt.Sprintf("%s_%d", postID, i+1)
		}
		item.Filename = BuildFilename(FilenameConfig{Author: result.Author, Title: result.Title, PostID: postID, Platform: result.Platform, Ext: item.Ext})
	}
}

func (s *Service) authorize(ctx context.Context, principal Principal, operation string) error {
	if s.accounts == nil {
		return nil
	}
	return s.accounts.Authorize(ctx, principal, operation)
}

func validateRemoteURL(rawURL string) error {
	if strings.TrimSpace(rawURL) == "" {
		return BadRequest("URL is required")
	}
	if err := browser.ValidateURL(rawURL); err != nil {
		return BadRequest("invalid or blocked URL")
	}
	return nil
}
