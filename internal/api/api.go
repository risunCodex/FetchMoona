package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/api/middleware"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/media"
	"fetchmoona/internal/storage"
)

var startedAt = time.Now()

const RoutePrefixHeader = "X-Fetchmoona-Route-Prefix"

type ExtractRequest struct {
	URL  string `json:"url"`
	Auth struct {
		Cookie string `json:"cookie,omitempty"`
	} `json:"auth,omitempty"`
}
type ExtractService interface {
	Extract(ctx context.Context, rawURL string, opts extract.ExtractOptions) (*extract.Result, error)
}
type DownloadService interface {
	Download(ctx context.Context, req media.DownloadRequest) (*media.DownloadResult, error)
}
type ConvertService interface {
	Convert(ctx context.Context, req media.ConvertRequest) (*media.ConvertResult, error)
}
type MergeService interface {
	Merge(ctx context.Context, req media.MergeRequest) (*media.MergeResult, error)
}
type JobService interface {
	Create(jobType string, runner storage.JobRunner) (*storage.Job, error)
	Get(id string) (*storage.Job, error)
	Artifact(id string) (*storage.Job, *storage.Artifact, error)
	ActiveCount() int
}
type ArtifactStore interface {
	SaveFile(srcPath, filename, contentType string, size int64) (*storage.Artifact, error)
}
type URLGuard interface {
	Validate(ctx context.Context, rawURL string) (*url.URL, error)
	ValidateForPlatform(ctx context.Context, rawURL, platform string) (*url.URL, error)
}
type MediaRequest struct {
	URL       string `json:"url"`
	Filename  string `json:"filename,omitempty"`
	Platform  string `json:"platform,omitempty"`
	Quality   string `json:"quality,omitempty"`
	UserAgent string `json:"user_agent,omitempty"`
	Format    string `json:"format,omitempty"`
	AudioOnly bool   `json:"audio_only,omitempty"`
	Async     bool   `json:"async,omitempty"`
	VideoURL  string `json:"video_url,omitempty"`
	AudioURL  string `json:"audio_url,omitempty"`
	Auth      struct {
		Cookie string `json:"cookie,omitempty"`
	} `json:"auth,omitempty"`
}
type JobRequest struct {
	Type string `json:"type"`
	MediaRequest
}
type successEnvelope struct {
	Success        bool  `json:"success"`
	ResponseTimeMS int64 `json:"response_time_ms"`
	Data           any   `json:"data"`
}
type errorEnvelope struct {
	Success        bool  `json:"success"`
	ResponseTimeMS int64 `json:"response_time_ms"`
	Error          struct {
		Kind      string `json:"kind,omitempty"`
		Code      string `json:"code"`
		Message   string `json:"message"`
		Retryable bool   `json:"retryable,omitempty"`
		RequestID string `json:"request_id,omitempty"`
	} `json:"error"`
}

type CacheStatsProvider interface{ Stats() extract.CacheStats }

type HealthOptions struct {
	Dependencies map[string]string
	Cache        CacheStatsProvider
	TempDir      string
	ActiveJobs   func() int
}

type SecurityOptions struct {
	Guard          URLGuard
	MaxOutputBytes int64
}

type RouterOptions struct {
	Health        HealthOptions
	Security      SecurityOptions
	Jobs          JobService
	ArtifactStore ArtifactStore
}

type healthData struct {
	Status       string            `json:"status"`
	StartedAt    time.Time         `json:"started_at"`
	Uptime       string            `json:"uptime"`
	Process      processState      `json:"process"`
	System       systemState       `json:"system"`
	Runtime      runtimeState      `json:"runtime"`
	Jobs         jobsState         `json:"jobs"`
	Cache        cacheState        `json:"cache"`
	TempStorage  tempStorageState  `json:"temp_storage"`
	Dependencies map[string]string `json:"dependencies"`
}

type processState struct {
	Memory memoryState `json:"memory"`
}

type systemState struct {
	RAM     storageState `json:"ram"`
	Storage storageState `json:"storage"`
	CPU     cpuState     `json:"cpu"`
}

type runtimeState struct {
	GOOS       string `json:"goos"`
	GOARCH     string `json:"goarch"`
	Goroutines int    `json:"goroutines"`
	GOMAXPROCS int    `json:"gomaxprocs"`
}

type memoryState struct {
	HeapAllocBytes uint64 `json:"heap_alloc_bytes"`
	HeapAlloc      string `json:"heap_alloc"`
	SysBytes       uint64 `json:"sys_bytes"`
	Sys            string `json:"sys"`
	HeapObjects    uint64 `json:"heap_objects"`
}

type storageState struct {
	TotalBytes uint64 `json:"total_bytes"`
	Total      string `json:"total"`
	FreeBytes  uint64 `json:"free_bytes"`
	Free       string `json:"free"`
	UsedBytes  uint64 `json:"used_bytes"`
	Used       string `json:"used"`
}

type cpuState struct {
	Cores     int    `json:"cores"`
	Name      string `json:"name"`
	Arch      string `json:"arch"`
	UsageNote string `json:"usage_note,omitempty"`
}

type jobsState struct {
	Active int `json:"active"`
}

type cacheState struct {
	Entries        int    `json:"entries"`
	BytesUsed      int64  `json:"bytes_used"`
	BytesUsedHuman string `json:"bytes_used_human"`
}

type tempStorageState struct {
	Root           string `json:"root,omitempty"`
	Entries        int    `json:"entries"`
	BytesUsed      int64  `json:"bytes_used"`
	BytesUsedHuman string `json:"bytes_used_human"`
}

type smartDownloadResult struct {
	FilePath       string
	Filename       string
	ContentType    string
	ContentBytes   int64
	SelectionMode  string
	DownloadMethod string
}

type extractResponseData struct {
	Source struct {
		URL            string `json:"url"`
		Platform       string `json:"platform"`
		ExtractProfile string `json:"extract_profile,omitempty"`
		ContentType    string `json:"content_type"`
	} `json:"source"`
	Metadata struct {
		Title        string             `json:"title,omitempty"`
		Author       extract.Author     `json:"author,omitempty"`
		Engagement   extract.Engagement `json:"engagement,omitempty"`
		Filename     string             `json:"filename,omitempty"`
		ThumbnailURL string             `json:"thumbnail_url,omitempty"`
		Visibility   string             `json:"visibility,omitempty"`
	} `json:"metadata"`
	Media []extract.MediaItem `json:"media"`
}

type jobResponseData struct {
	ID              string            `json:"id"`
	Type            string            `json:"type"`
	State           string            `json:"state"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
	SelectedFormats []string          `json:"selected_formats,omitempty"`
	Artifact        *storage.Artifact `json:"artifact,omitempty"`
	Error           *storage.JobError `json:"error,omitempty"`
	StatusURL       string            `json:"status_url"`
	ArtifactURL     string            `json:"artifact_url"`
}

type healthCacheEntry struct {
	mu        sync.Mutex
	root      string
	expiresAt time.Time
	state     tempStorageState
}

var tempStorageCache healthCacheEntry

func NewRouter(logger *slog.Logger, service ExtractService, downloadSvc DownloadService, convertSvc ConvertService, mergeSvc MergeService, options RouterOptions) http.Handler {
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	return middleware.Chain(NewMux(logger, service, downloadSvc, convertSvc, mergeSvc, options), middleware.RequestID(), middleware.Logging(logger), middleware.Recover(logger))
}

func NewMux(logger *slog.Logger, service ExtractService, downloadSvc DownloadService, convertSvc ConvertService, mergeSvc MergeService, options RouterOptions) *http.ServeMux {
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	mux := http.NewServeMux()
	mux.Handle("GET /health", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w, r)
			return
		}
		writeSuccess(w, r, http.StatusOK, buildHealthData(options.Health))
	}))
	mux.Handle("POST /api/v1/extract", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, r)
			return
		}
		if service == nil {
			writeError(w, r, extract.WrapCode(extract.KindInternal, "extract_service_unavailable", "extract service is not configured", false, nil))
			return
		}
		req, err := decodeExtractRequest(r)
		if err != nil {
			writeError(w, r, err)
			return
		}
		if err := validateCookiePolicy(req.Auth.Cookie, req.URL); err != nil {
			writeError(w, r, err)
			return
		}
		if err := validateURLPolicy(r.Context(), options.Security.Guard, req.URL, ""); err != nil {
			writeError(w, r, err)
			return
		}
		result, err := service.Extract(r.Context(), req.URL, extract.ExtractOptions{CookieHeader: req.Auth.Cookie, UseAuth: req.Auth.Cookie != ""})
		if err != nil {
			writeError(w, r, err)
			return
		}
		stats.recordExtraction(1)
		writeSuccess(w, r, http.StatusOK, buildExtractResponse(result))
	}))
	mux.Handle("POST /api/v1/download", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, r)
			return
		}
		if downloadSvc == nil && mergeSvc == nil && convertSvc == nil {
			writeError(w, r, extract.WrapCode(extract.KindInternal, "download_service_unavailable", "download service is not configured", false, nil))
			return
		}
		req, err := decodeMediaRequest(r)
		if err != nil {
			writeError(w, r, err)
			return
		}
		if err := validateCookiePolicy(req.Auth.Cookie, req.URL, req.VideoURL, req.AudioURL); err != nil {
			writeError(w, r, err)
			return
		}
		if err := validateMediaRequestURLs(r.Context(), options.Security.Guard, req.URL, req.VideoURL, req.AudioURL, req.Platform); err != nil {
			writeError(w, r, err)
			return
		}
		if shouldRespondAsync(r, req, options) {
			jobReq := JobRequest{Type: "download", MediaRequest: req}
			job, err := createAsyncJob(options, service, downloadSvc, convertSvc, mergeSvc, jobReq)
			if err != nil {
				writeError(w, r, err)
				return
			}
			writeSuccess(w, r, http.StatusAccepted, map[string]any{"mode": "async", "job": buildJobResponse(job, routePrefixForRequest(r))})
			return
		}
		result, err := handleSmartDownload(r.Context(), req, service, downloadSvc, convertSvc, mergeSvc)
		if err != nil {
			writeError(w, r, err)
			return
		}
		if err := validateOutputSize(result.ContentBytes, options.Security.MaxOutputBytes); err != nil {
			_ = os.RemoveAll(filepath.Dir(result.FilePath))
			writeError(w, r, err)
			return
		}
		defer os.RemoveAll(filepath.Dir(result.FilePath))
		if strings.TrimSpace(result.SelectionMode) != "" {
			w.Header().Set("X-Fetchmoona-Mode", result.SelectionMode)
		}
		if strings.TrimSpace(result.DownloadMethod) != "" {
			w.Header().Set("X-Fetchmoona-Downloader", result.DownloadMethod)
		}
		stats.recordDownload(1)
		serveFileDownload(w, r, result.FilePath, result.Filename, result.ContentType, result.ContentBytes)
	}))
	mux.Handle("POST /api/v1/convert", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, r)
			return
		}
		if convertSvc == nil {
			writeError(w, r, extract.WrapCode(extract.KindInternal, "convert_service_unavailable", "convert service is not configured", false, nil))
			return
		}
		req, err := decodeMediaRequest(r)
		if err != nil {
			writeError(w, r, err)
			return
		}
		if err := validateCookiePolicy(req.Auth.Cookie, req.URL); err != nil {
			writeError(w, r, err)
			return
		}
		if err := validateURLPolicy(r.Context(), options.Security.Guard, req.URL, req.Platform); err != nil {
			writeError(w, r, err)
			return
		}
		result, err := convertSvc.Convert(r.Context(), media.ConvertRequest{URL: req.URL, Filename: req.Filename, Format: req.Format, AudioOnly: req.AudioOnly, UserAgent: req.UserAgent, CookieHeader: req.Auth.Cookie})
		if err != nil {
			writeError(w, r, err)
			return
		}
		if err := validateOutputSize(result.ContentBytes, options.Security.MaxOutputBytes); err != nil {
			_ = os.Remove(result.FilePath)
			writeError(w, r, err)
			return
		}
		defer os.Remove(result.FilePath)
		stats.recordDownload(1)
		serveFileDownload(w, r, result.FilePath, result.Filename, result.ContentType, result.ContentBytes)
	}))
	mux.Handle("POST /api/v1/merge", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, r)
			return
		}
		if mergeSvc == nil {
			writeError(w, r, extract.WrapCode(extract.KindInternal, "merge_service_unavailable", "merge service is not configured", false, nil))
			return
		}
		req, err := decodeMediaRequest(r)
		if err != nil {
			writeError(w, r, err)
			return
		}
		if err := validateCookiePolicy(req.Auth.Cookie, req.URL, req.VideoURL, req.AudioURL); err != nil {
			writeError(w, r, err)
			return
		}
		if req.URL != "" {
			if err := validateURLPolicy(r.Context(), options.Security.Guard, req.URL, req.Platform); err != nil {
				writeError(w, r, err)
				return
			}
		} else {
			if err := validateURLPolicy(r.Context(), options.Security.Guard, req.VideoURL, req.Platform); err != nil {
				writeError(w, r, err)
				return
			}
			if err := validateURLPolicy(r.Context(), options.Security.Guard, req.AudioURL, req.Platform); err != nil {
				writeError(w, r, err)
				return
			}
		}
		result, err := mergeSvc.Merge(r.Context(), media.MergeRequest{URL: req.URL, Quality: req.Quality, VideoURL: req.VideoURL, AudioURL: req.AudioURL, Filename: req.Filename, Format: req.Format, UserAgent: req.UserAgent, CookieHeader: req.Auth.Cookie})
		if err != nil {
			writeError(w, r, err)
			return
		}
		if err := validateOutputSize(result.ContentBytes, options.Security.MaxOutputBytes); err != nil {
			_ = os.Remove(result.FilePath)
			writeError(w, r, err)
			return
		}
		defer os.Remove(result.FilePath)
		stats.recordDownload(1)
		serveFileDownload(w, r, result.FilePath, result.Filename, result.ContentType, result.ContentBytes)
	}))
	mux.Handle("POST /api/v1/jobs", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, r)
			return
		}
		if options.Jobs == nil || options.ArtifactStore == nil {
			writeError(w, r, extract.WrapCode(extract.KindInternal, "job_service_unavailable", "job service is not configured", false, nil))
			return
		}
		jobReq, err := decodeJobRequest(r)
		if err != nil {
			writeError(w, r, err)
			return
		}
		if err := validateCookiePolicy(jobReq.Auth.Cookie, jobReq.URL, jobReq.VideoURL, jobReq.AudioURL); err != nil {
			writeError(w, r, err)
			return
		}
		job, err := createAsyncJob(options, service, downloadSvc, convertSvc, mergeSvc, jobReq)
		if err != nil {
			writeError(w, r, err)
			return
		}
		writeSuccess(w, r, http.StatusAccepted, buildJobResponse(job, routePrefixForRequest(r)))
	}))
	mux.Handle("GET /api/v1/jobs/{id}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w, r)
			return
		}
		if options.Jobs == nil {
			writeError(w, r, extract.WrapCode(extract.KindInternal, "job_service_unavailable", "job service is not configured", false, nil))
			return
		}
		job, err := options.Jobs.Get(r.PathValue("id"))
		if err != nil {
			writeError(w, r, extract.WrapCode(extract.KindInvalidInput, "job_not_found", "job not found", false, err))
			return
		}
		writeSuccess(w, r, http.StatusOK, buildJobResponse(job, routePrefixForRequest(r)))
	}))
	mux.Handle("GET /api/v1/jobs/{id}/artifact", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w, r)
			return
		}
		if options.Jobs == nil {
			writeError(w, r, extract.WrapCode(extract.KindInternal, "job_service_unavailable", "job service is not configured", false, nil))
			return
		}
		_, artifact, err := options.Jobs.Artifact(r.PathValue("id"))
		if err != nil || artifact == nil {
			writeError(w, r, extract.WrapCode(extract.KindInvalidInput, "artifact_missing", "artifact is unavailable", false, err))
			return
		}
		stats.recordDownload(1)
		serveFileDownload(w, r, artifact.Path, artifact.Filename, artifact.ContentType, artifact.ContentBytes)
	}))
	mux.Handle("GET /api/v1/stats", http.HandlerFunc(handleStats))
	mux.Handle("POST /api/v1/stats/log", http.HandlerFunc(handleStatsLog))
	return mux
}

func decodeExtractRequest(r *http.Request) (ExtractRequest, error) {
	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	var req ExtractRequest
	if err := decoder.Decode(&req); err != nil {
		return ExtractRequest{}, extract.WrapCode(extract.KindInvalidInput, "invalid_request_body", "invalid request body", false, err)
	}
	req.URL = strings.TrimSpace(req.URL)
	req.Auth.Cookie = strings.TrimSpace(req.Auth.Cookie)
	if req.URL == "" {
		return ExtractRequest{}, extract.WrapCode(extract.KindInvalidInput, "extract_url_required", "url is required", false, nil)
	}
	if len(req.Auth.Cookie) > 16384 {
		return ExtractRequest{}, extract.WrapCode(extract.KindInvalidInput, "cookie_too_large", "cookie is too large", false, nil)
	}
	return req, nil
}
func decodeMediaRequest(r *http.Request) (MediaRequest, error) {
	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	var req MediaRequest
	if err := decoder.Decode(&req); err != nil {
		return MediaRequest{}, extract.WrapCode(extract.KindInvalidInput, "invalid_request_body", "invalid request body", false, err)
	}
	req.URL = strings.TrimSpace(req.URL)
	req.Filename = strings.TrimSpace(req.Filename)
	req.Platform = strings.TrimSpace(req.Platform)
	req.Quality = strings.TrimSpace(req.Quality)
	req.UserAgent = strings.TrimSpace(req.UserAgent)
	req.Format = strings.TrimSpace(req.Format)
	req.VideoURL = strings.TrimSpace(req.VideoURL)
	req.AudioURL = strings.TrimSpace(req.AudioURL)
	req.Auth.Cookie = strings.TrimSpace(req.Auth.Cookie)
	if err := validateMediaRequestShape(req.URL, req.VideoURL, req.AudioURL); err != nil {
		return MediaRequest{}, err
	}
	if len(req.Auth.Cookie) > 16384 {
		return MediaRequest{}, extract.WrapCode(extract.KindInvalidInput, "cookie_too_large", "cookie is too large", false, nil)
	}
	return req, nil
}

func shouldRespondAsync(r *http.Request, req MediaRequest, options RouterOptions) bool {
	if options.Jobs == nil || options.ArtifactStore == nil {
		return false
	}
	if req.Async {
		return true
	}
	if strings.Contains(strings.ToLower(strings.TrimSpace(r.Header.Get("Prefer"))), "respond-async") {
		return true
	}
	if req.AudioOnly && !looksLikeDirectMediaURL(req.URL) {
		return true
	}
	if strings.TrimSpace(req.Quality) != "" {
		return true
	}
	if strings.TrimSpace(req.VideoURL) != "" || strings.TrimSpace(req.AudioURL) != "" {
		return true
	}
	return false
}

func decodeJobRequest(r *http.Request) (JobRequest, error) {
	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	var req JobRequest
	if err := decoder.Decode(&req); err != nil {
		return JobRequest{}, extract.WrapCode(extract.KindInvalidInput, "invalid_request_body", "invalid request body", false, err)
	}
	req.Type = strings.ToLower(strings.TrimSpace(req.Type))
	req.URL = strings.TrimSpace(req.URL)
	req.Filename = strings.TrimSpace(req.Filename)
	req.Platform = strings.TrimSpace(req.Platform)
	req.Quality = strings.TrimSpace(req.Quality)
	req.UserAgent = strings.TrimSpace(req.UserAgent)
	req.Format = strings.TrimSpace(req.Format)
	req.VideoURL = strings.TrimSpace(req.VideoURL)
	req.AudioURL = strings.TrimSpace(req.AudioURL)
	req.Auth.Cookie = strings.TrimSpace(req.Auth.Cookie)
	if req.Type != "download" && req.Type != "convert" && req.Type != "merge" {
		return JobRequest{}, extract.WrapCode(extract.KindInvalidInput, "job_type_invalid", "job type is invalid", false, nil)
	}
	if err := validateJobRequestShape(req); err != nil {
		return JobRequest{}, err
	}
	if len(req.Auth.Cookie) > 16384 {
		return JobRequest{}, extract.WrapCode(extract.KindInvalidInput, "cookie_too_large", "cookie is too large", false, nil)
	}
	return req, nil
}

func validateURLPolicy(ctx context.Context, guard URLGuard, rawURL, platform string) error {
	if guard == nil || strings.TrimSpace(rawURL) == "" {
		return nil
	}
	var err error
	if strings.TrimSpace(platform) != "" {
		_, err = guard.ValidateForPlatform(ctx, rawURL, platform)
	} else {
		_, err = guard.Validate(ctx, rawURL)
	}
	if err != nil {
		return extract.WrapCode(extract.KindInvalidInput, "blocked_destination", "url is blocked by security policy", false, err)
	}
	return nil
}

func validateMediaRequestURLs(ctx context.Context, guard URLGuard, rawURL, videoURL, audioURL, platform string) error {
	if strings.TrimSpace(rawURL) != "" {
		return validateURLPolicy(ctx, guard, rawURL, platform)
	}
	if err := validateURLPolicy(ctx, guard, videoURL, platform); err != nil {
		return err
	}
	if err := validateURLPolicy(ctx, guard, audioURL, platform); err != nil {
		return err
	}
	return nil
}

func validateCookiePolicy(cookieHeader string, rawURLs ...string) error {
	if strings.TrimSpace(cookieHeader) == "" {
		return nil
	}
	for _, rawURL := range rawURLs {
		rawURL = strings.TrimSpace(rawURL)
		if rawURL == "" {
			continue
		}
		parsed, err := url.Parse(rawURL)
		if err != nil {
			return extract.WrapCode(extract.KindInvalidInput, "cookie_host_invalid", "cookie host is invalid", false, err)
		}
		if strings.TrimSpace(parsed.Hostname()) == "" {
			return extract.WrapCode(extract.KindInvalidInput, "cookie_host_invalid", "cookie host is invalid", false, nil)
		}
	}
	return nil
}

func validateMediaRequestShape(rawURL, videoURL, audioURL string) error {
	hasURL := strings.TrimSpace(rawURL) != ""
	hasVideo := strings.TrimSpace(videoURL) != ""
	hasAudio := strings.TrimSpace(audioURL) != ""
	if hasURL && (hasVideo || hasAudio) {
		return extract.WrapCode(extract.KindInvalidInput, "media_request_ambiguous", "use either url or explicit video_url/audio_url, not both", false, nil)
	}
	if !hasURL && (!hasVideo || !hasAudio) {
		return extract.WrapCode(extract.KindInvalidInput, "media_url_required", "url is required", false, nil)
	}
	return nil
}

func validateJobRequestShape(req JobRequest) error {
	if err := validateMediaRequestShape(req.URL, req.VideoURL, req.AudioURL); err != nil {
		if req.Type == "convert" && strings.TrimSpace(req.URL) == "" {
			return extract.WrapCode(extract.KindInvalidInput, "convert_url_required", "url is required", false, nil)
		}
		if req.Type == "merge" && strings.TrimSpace(req.URL) == "" {
			return extract.WrapCode(extract.KindInvalidInput, "merge_pair_required", "video_url and audio_url are required", false, nil)
		}
		return err
	}
	if req.Type == "convert" && strings.TrimSpace(req.URL) == "" {
		return extract.WrapCode(extract.KindInvalidInput, "convert_url_required", "url is required", false, nil)
	}
	return nil
}

func validateOutputSize(size, maxBytes int64) error {
	if maxBytes <= 0 || size <= maxBytes {
		return nil
	}
	return extract.WrapCode(extract.KindInvalidInput, "output_too_large", "output exceeds configured size limit", false, nil)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func selectedFormatsForDownloadJob(req JobRequest, mode string) []string {
	parts := []string{}
	if strings.TrimSpace(req.Quality) != "" {
		parts = append(parts, strings.TrimSpace(req.Quality))
	}
	if strings.TrimSpace(req.Format) != "" {
		parts = append(parts, strings.TrimSpace(req.Format))
	}
	if strings.TrimSpace(mode) != "" {
		parts = append(parts, strings.TrimSpace(mode))
	}
	return parts
}

func buildJobResponse(job *storage.Job, prefix string) jobResponseData {
	var out jobResponseData
	if job == nil {
		return out
	}
	prefix = normalizeRoutePrefix(prefix)
	out.ID = job.ID
	out.Type = job.Type
	out.State = job.State
	out.CreatedAt = job.CreatedAt
	out.UpdatedAt = job.UpdatedAt
	out.SelectedFormats = job.SelectedFormats
	out.Artifact = job.Artifact
	out.Error = job.Error
	out.StatusURL = prefix + "/jobs/" + job.ID
	out.ArtifactURL = prefix + "/jobs/" + job.ID + "/artifact"
	return out
}

func routePrefixForRequest(r *http.Request) string {
	if r == nil {
		return "/api/v1"
	}
	if prefix := strings.TrimSpace(r.Header.Get(RoutePrefixHeader)); prefix != "" {
		return normalizeRoutePrefix(prefix)
	}
	if strings.HasPrefix(strings.TrimSpace(r.URL.Path), "/api/web/") {
		return "/api/web"
	}
	return "/api/v1"
}

func normalizeRoutePrefix(prefix string) string {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return "/api/v1"
	}
	prefix = strings.TrimRight(prefix, "/")
	if !strings.HasPrefix(prefix, "/") {
		prefix = "/" + prefix
	}
	return prefix
}

func createAsyncJob(options RouterOptions, extractSvc ExtractService, downloadSvc DownloadService, convertSvc ConvertService, mergeSvc MergeService, req JobRequest) (*storage.Job, error) {
	if options.Jobs == nil || options.ArtifactStore == nil {
		return nil, extract.WrapCode(extract.KindInternal, "job_service_unavailable", "job service is not configured", false, nil)
	}
	runner := func(ctx context.Context, update func(string)) (*storage.Artifact, storage.JobMetadata, *storage.JobError) {
		switch req.Type {
		case "download":
			if downloadSvc == nil && mergeSvc == nil && convertSvc == nil {
				return nil, storage.JobMetadata{}, &storage.JobError{Code: "download_service_unavailable", Message: "download service is not configured"}
			}
			if err := validateMediaRequestURLs(ctx, options.Security.Guard, req.URL, req.VideoURL, req.AudioURL, req.Platform); err != nil {
				return nil, storage.JobMetadata{}, jobError(err)
			}
			mediaReq := MediaRequest{URL: req.URL, Filename: req.Filename, Platform: req.Platform, Quality: req.Quality, UserAgent: req.UserAgent, Format: req.Format, VideoURL: req.VideoURL, AudioURL: req.AudioURL, AudioOnly: req.AudioOnly}
			mediaReq.Auth.Cookie = req.Auth.Cookie
			result, err := handleSmartDownload(ctx, mediaReq, extractSvc, downloadSvc, convertSvc, mergeSvc)
			if err != nil {
				return nil, storage.JobMetadata{}, jobError(err)
			}
			if err := validateOutputSize(result.ContentBytes, options.Security.MaxOutputBytes); err != nil {
				_ = os.RemoveAll(filepath.Dir(result.FilePath))
				return nil, storage.JobMetadata{}, jobError(err)
			}
			artifact, err := options.ArtifactStore.SaveFile(result.FilePath, result.Filename, result.ContentType, result.ContentBytes)
			if err != nil {
				return nil, storage.JobMetadata{}, &storage.JobError{Code: "artifact_store_failed", Message: err.Error()}
			}
			return artifact, storage.JobMetadata{SelectedFormats: selectedFormatsForDownloadJob(req, result.SelectionMode)}, nil
		case "convert":
			if convertSvc == nil {
				return nil, storage.JobMetadata{}, &storage.JobError{Code: "convert_service_unavailable", Message: "convert service is not configured"}
			}
			if err := validateURLPolicy(ctx, options.Security.Guard, req.URL, req.Platform); err != nil {
				return nil, storage.JobMetadata{}, jobError(err)
			}
			result, err := convertSvc.Convert(ctx, media.ConvertRequest{URL: req.URL, Filename: req.Filename, Format: req.Format, AudioOnly: req.AudioOnly, UserAgent: req.UserAgent, CookieHeader: req.Auth.Cookie})
			if err != nil {
				return nil, storage.JobMetadata{}, jobError(err)
			}
			if err := validateOutputSize(result.ContentBytes, options.Security.MaxOutputBytes); err != nil {
				_ = os.Remove(result.FilePath)
				return nil, storage.JobMetadata{}, jobError(err)
			}
			artifact, err := options.ArtifactStore.SaveFile(result.FilePath, result.Filename, result.ContentType, result.ContentBytes)
			if err != nil {
				return nil, storage.JobMetadata{}, &storage.JobError{Code: "artifact_store_failed", Message: err.Error()}
			}
			return artifact, storage.JobMetadata{}, nil
		case "merge":
			if mergeSvc == nil {
				return nil, storage.JobMetadata{}, &storage.JobError{Code: "merge_service_unavailable", Message: "merge service is not configured"}
			}
			if req.URL != "" {
				if err := validateURLPolicy(ctx, options.Security.Guard, req.URL, req.Platform); err != nil {
					return nil, storage.JobMetadata{}, jobError(err)
				}
			} else {
				if err := validateURLPolicy(ctx, options.Security.Guard, req.VideoURL, req.Platform); err != nil {
					return nil, storage.JobMetadata{}, jobError(err)
				}
				if err := validateURLPolicy(ctx, options.Security.Guard, req.AudioURL, req.Platform); err != nil {
					return nil, storage.JobMetadata{}, jobError(err)
				}
			}
			result, err := mergeSvc.Merge(ctx, media.MergeRequest{URL: req.URL, Quality: req.Quality, VideoURL: req.VideoURL, AudioURL: req.AudioURL, Filename: req.Filename, Format: req.Format, UserAgent: req.UserAgent, CookieHeader: req.Auth.Cookie})
			if err != nil {
				return nil, storage.JobMetadata{}, jobError(err)
			}
			if err := validateOutputSize(result.ContentBytes, options.Security.MaxOutputBytes); err != nil {
				_ = os.Remove(result.FilePath)
				return nil, storage.JobMetadata{}, jobError(err)
			}
			artifact, err := options.ArtifactStore.SaveFile(result.FilePath, result.Filename, result.ContentType, result.ContentBytes)
			if err != nil {
				return nil, storage.JobMetadata{}, &storage.JobError{Code: "artifact_store_failed", Message: err.Error()}
			}
			return artifact, storage.JobMetadata{SelectedFormats: result.SelectedFormatIDs}, nil
		default:
			return nil, storage.JobMetadata{}, &storage.JobError{Code: "job_type_invalid", Message: "job type is invalid"}
		}
	}
	return options.Jobs.Create(req.Type, runner)
}

func jobError(err error) *storage.JobError {
	if appErr := extract.AsAppError(err); appErr != nil {
		return &storage.JobError{Code: appErr.CodeValue(), Message: extract.SafeMessage(err), Retryable: appErr.Retryable}
	}
	if err == nil {
		return nil
	}
	return &storage.JobError{Code: "internal", Message: extract.SafeMessage(err)}
}

func writeMethodNotAllowed(w http.ResponseWriter, r *http.Request) {
	var payload errorEnvelope
	payload.Success = false
	payload.ResponseTimeMS = responseTimeMS(r)
	payload.Error.Kind = string(extract.KindInvalidInput)
	payload.Error.Code = "method_not_allowed"
	payload.Error.Message = "method not allowed"
	payload.Error.RequestID = middleware.FromContext(r.Context())
	writeJSON(w, http.StatusMethodNotAllowed, payload)
}

func writeSuccess(w http.ResponseWriter, r *http.Request, status int, data any) {
	writeJSON(w, status, successEnvelope{Success: true, ResponseTimeMS: responseTimeMS(r), Data: data})
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	var payload errorEnvelope
	payload.Success = false
	payload.ResponseTimeMS = responseTimeMS(r)
	if appErr := extract.AsAppError(err); appErr != nil && appErr.Kind != "" {
		payload.Error.Kind = string(appErr.Kind)
		payload.Error.Code = appErr.CodeValue()
		payload.Error.Retryable = appErr.Retryable
	} else {
		payload.Error.Kind = string(extract.KindInternal)
		payload.Error.Code = string(extract.KindInternal)
	}
	payload.Error.Message = extract.SafeMessage(err)
	if r != nil {
		payload.Error.RequestID = middleware.FromContext(r.Context())
	}
	writeJSON(w, statusFromError(err), payload)
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func responseTimeMS(r *http.Request) int64 {
	if r == nil {
		return 0
	}
	startedAt := middleware.StartedAtFromContext(r.Context())
	if startedAt.IsZero() {
		return 0
	}
	return time.Since(startedAt).Milliseconds()
}

func buildExtractResponse(result *extract.Result) extractResponseData {
	var out extractResponseData
	if result == nil {
		return out
	}
	out.Source.URL = strings.TrimSpace(result.SourceURL)
	out.Source.Platform = strings.TrimSpace(result.Platform)
	out.Source.ExtractProfile = strings.TrimSpace(result.ExtractProfile)
	out.Source.ContentType = strings.TrimSpace(result.ContentType)
	out.Metadata.Title = strings.TrimSpace(result.Title)
	out.Metadata.Author = result.Author
	out.Metadata.Engagement = result.Engagement
	out.Metadata.Filename = strings.TrimSpace(result.Filename)
	out.Metadata.ThumbnailURL = primaryThumbnailURL(result)
	out.Metadata.Visibility = strings.TrimSpace(result.Visibility)
	out.Media = result.Media
	return out
}

func primaryThumbnailURL(result *extract.Result) string {
	if result == nil {
		return ""
	}
	for _, item := range result.Media {
		if strings.TrimSpace(item.ThumbnailURL) != "" {
			return strings.TrimSpace(item.ThumbnailURL)
		}
	}
	return ""
}

func handleSmartDownload(ctx context.Context, req MediaRequest, extractSvc ExtractService, downloadSvc DownloadService, convertSvc ConvertService, mergeSvc MergeService) (*smartDownloadResult, error) {
	if shouldUseExtractedAudioPath(req, extractSvc) {
		return handleExtractedAudioDownload(ctx, req, extractSvc, downloadSvc, convertSvc)
	}
	if shouldUseConvertPath(req) {
		if convertSvc == nil {
			return nil, extract.WrapCode(extract.KindInternal, "convert_service_unavailable", "convert service is not configured", false, nil)
		}
		result, err := convertSvc.Convert(ctx, media.ConvertRequest{URL: req.URL, Filename: req.Filename, Format: req.Format, AudioOnly: req.AudioOnly, UserAgent: req.UserAgent, CookieHeader: req.Auth.Cookie})
		if err != nil {
			return nil, err
		}
		return &smartDownloadResult{FilePath: result.FilePath, Filename: result.Filename, ContentType: result.ContentType, ContentBytes: result.ContentBytes, SelectionMode: "convert", DownloadMethod: "ffmpeg"}, nil
	}
	if shouldUseMergePath(req, extractSvc) {
		if mergeSvc == nil {
			return nil, extract.WrapCode(extract.KindInternal, "merge_service_unavailable", "merge service is not configured", false, nil)
		}
		result, err := mergeSvc.Merge(ctx, media.MergeRequest{URL: req.URL, Quality: req.Quality, VideoURL: req.VideoURL, AudioURL: req.AudioURL, Filename: req.Filename, Format: req.Format, UserAgent: req.UserAgent, CookieHeader: req.Auth.Cookie})
		if err != nil {
			return nil, err
		}
		return &smartDownloadResult{FilePath: result.FilePath, Filename: result.Filename, ContentType: result.ContentType, ContentBytes: result.ContentBytes, SelectionMode: firstNonEmpty(strings.TrimSpace(result.SelectionMode), "merge"), DownloadMethod: firstNonEmpty(strings.TrimSpace(result.DownloadMethod), "merge")}, nil
	}
	if downloadSvc == nil {
		return nil, extract.WrapCode(extract.KindInternal, "download_service_unavailable", "download service is not configured", false, nil)
	}
	result, err := downloadSvc.Download(ctx, media.DownloadRequest{URL: req.URL, Filename: req.Filename, Platform: req.Platform, UserAgent: req.UserAgent, CookieHeader: req.Auth.Cookie})
	if err != nil {
		return nil, err
	}
	return &smartDownloadResult{FilePath: result.FilePath, Filename: result.Filename, ContentType: result.ContentType, ContentBytes: result.ContentBytes, SelectionMode: "direct", DownloadMethod: firstNonEmpty(strings.TrimSpace(result.Method), "direct")}, nil
}

func handleExtractedAudioDownload(ctx context.Context, req MediaRequest, extractSvc ExtractService, downloadSvc DownloadService, convertSvc ConvertService) (*smartDownloadResult, error) {
	if extractSvc == nil {
		return nil, extract.WrapCode(extract.KindInternal, "extract_service_unavailable", "extract service is not configured", false, nil)
	}
	if downloadSvc == nil {
		return nil, extract.WrapCode(extract.KindInternal, "download_service_unavailable", "download service is not configured", false, nil)
	}
	result, err := extractSvc.Extract(ctx, req.URL, extract.ExtractOptions{CookieHeader: req.Auth.Cookie, UseAuth: req.Auth.Cookie != ""})
	if err != nil {
		return nil, err
	}
	source := selectBestAudioSource(result, req.Format)
	if source == nil {
		return nil, extract.WrapCode(extract.KindExtractionFailed, "selector_no_match", "no audio source matched request", false, nil)
	}
	filename := strings.TrimSpace(req.Filename)
	if filename == "" && result != nil {
		filename = result.Filename
	}
	if filename != "" {
		ext := strings.TrimSpace(req.Format)
		if ext == "" {
			ext = strings.TrimSpace(source.Container)
		}
		filename = extract.EnsureFilenameExtension(filename, ext)
	}
	if isHLSLikeAudioSource(source) && convertSvc == nil {
		return nil, extract.WrapCode(extract.KindInternal, "convert_service_unavailable", "convert service is not configured", false, nil)
	}
	if canDirectDownloadAudioSource(strings.TrimSpace(req.Format), source) || convertSvc == nil {
		downloaded, err := downloadSvc.Download(ctx, media.DownloadRequest{URL: source.URL, Filename: filename, Platform: result.Platform, UserAgent: req.UserAgent, CookieHeader: cookieForDirectSource(req.Auth.Cookie, req.URL, source.URL), Referer: source.Referer, Origin: source.Origin})
		if err != nil {
			return nil, err
		}
		return &smartDownloadResult{FilePath: downloaded.FilePath, Filename: downloaded.Filename, ContentType: downloaded.ContentType, ContentBytes: downloaded.ContentBytes, SelectionMode: "audio_direct", DownloadMethod: firstNonEmpty(strings.TrimSpace(downloaded.Method), "direct")}, nil
	}
	converted, err := convertSvc.Convert(ctx, media.ConvertRequest{URL: source.URL, Filename: filename, Format: req.Format, AudioOnly: true, UserAgent: req.UserAgent, CookieHeader: cookieForDirectSource(req.Auth.Cookie, req.URL, source.URL)})
	if err != nil {
		return nil, err
	}
	return &smartDownloadResult{FilePath: converted.FilePath, Filename: converted.Filename, ContentType: converted.ContentType, ContentBytes: converted.ContentBytes, SelectionMode: "audio_convert", DownloadMethod: "ffmpeg"}, nil
}

func shouldUseConvertPath(req MediaRequest) bool {
	if req.AudioOnly {
		return true
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	return format == "mp3"
}

func shouldUseExtractedAudioPath(req MediaRequest, extractSvc ExtractService) bool {
	if !req.AudioOnly || extractSvc == nil {
		return false
	}
	return !looksLikeDirectMediaURL(req.URL)
}

func shouldUseMergePath(req MediaRequest, extractSvc ExtractService) bool {
	if strings.TrimSpace(req.VideoURL) != "" || strings.TrimSpace(req.AudioURL) != "" {
		return true
	}
	if strings.TrimSpace(req.Quality) != "" {
		return true
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format != "" && format != "mp4" {
		return true
	}
	if extractSvc == nil {
		return false
	}
	return !looksLikeDirectMediaURL(req.URL)
}

func looksLikeDirectMediaURL(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	mime := strings.ToLower(strings.TrimSpace(parsed.Query().Get("mime")))
	if strings.HasPrefix(mime, "video/") || strings.HasPrefix(mime, "audio/") {
		return true
	}
	ext := strings.ToLower(strings.TrimSpace(filepath.Ext(parsed.Path)))
	switch ext {
	case ".mp4", ".m4a", ".mp3", ".webm", ".mov", ".mkv", ".jpg", ".jpeg", ".png", ".gif", ".webp":
		return true
	default:
		return false
	}
}

func selectBestAudioSource(result *extract.Result, desiredFormat string) *extract.MediaSource {
	if result == nil {
		return nil
	}
	format := strings.ToLower(strings.TrimSpace(desiredFormat))
	var best *extract.MediaSource
	bestScore := -1
	for _, item := range result.Media {
		if strings.TrimSpace(item.Type) != "audio" {
			continue
		}
		for i := range item.Sources {
			source := item.Sources[i]
			score := audioSourceScore(source, format)
			if score > bestScore {
				copy := source
				best = &copy
				bestScore = score
			}
		}
	}
	return best
}

func audioSourceScore(source extract.MediaSource, desiredFormat string) int {
	score := 0
	container := strings.ToLower(strings.TrimSpace(source.Container))
	protocol := strings.ToLower(strings.TrimSpace(source.Protocol))
	if desiredFormat != "" && container == desiredFormat {
		score += 100
	}
	if protocol == "http" || protocol == "https" {
		score += 50
	}
	if source.FileSizeBytes > 0 {
		score += 10
	}
	if container == "mp3" {
		score += 5
	}
	if protocol == "m3u8_native" {
		score -= 10
	}
	return score
}

func canDirectDownloadAudioSource(format string, source *extract.MediaSource) bool {
	if source == nil {
		return false
	}
	if isHLSLikeAudioSource(source) {
		return false
	}
	format = strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		return true
	}
	return strings.ToLower(strings.TrimSpace(source.Container)) == format
}

func isHLSLikeAudioSource(source *extract.MediaSource) bool {
	if source == nil {
		return false
	}
	protocol := strings.ToLower(strings.TrimSpace(source.Protocol))
	if protocol == "m3u8" || protocol == "m3u8_native" {
		return true
	}
	return strings.Contains(strings.ToLower(strings.TrimSpace(source.URL)), ".m3u8")
}

func cookieForDirectSource(cookieHeader string, pageURL string, sourceURL string) string {
	if strings.TrimSpace(cookieHeader) == "" {
		return ""
	}
	pageHost := hostFromRawURL(pageURL)
	sourceHost := hostFromRawURL(sourceURL)
	if pageHost == "" || sourceHost == "" || !strings.EqualFold(pageHost, sourceHost) {
		return ""
	}
	return cookieHeader
}

func cookieForExplicitPairSource(cookieHeader string, currentURL string, peerURL string) string {
	if strings.TrimSpace(cookieHeader) == "" {
		return ""
	}
	currentHost := hostFromRawURL(currentURL)
	peerHost := hostFromRawURL(peerURL)
	if currentHost == "" || peerHost == "" || !strings.EqualFold(currentHost, peerHost) {
		return ""
	}
	return cookieHeader
}

func hostFromRawURL(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(parsed.Hostname()))
}

func statusFromError(err error) int {
	switch {
	case extract.IsKind(err, extract.KindInvalidInput):
		return http.StatusBadRequest
	case extract.IsKind(err, extract.KindAuthRequired):
		return http.StatusUnauthorized
	case extract.IsKind(err, extract.KindUnsupportedPlatform):
		return http.StatusUnprocessableEntity
	case extract.IsKind(err, extract.KindUpstreamFailure):
		return http.StatusBadGateway
	case extract.IsKind(err, extract.KindTimeout):
		return http.StatusGatewayTimeout
	default:
		return http.StatusInternalServerError
	}
}

func serveFileDownload(w http.ResponseWriter, r *http.Request, path, filename, contentType string, size int64) {
	file, err := os.Open(path)
	if err != nil {
		writeError(w, r, extract.WrapCode(extract.KindInternal, "artifact_open_failed", "failed to open output file", false, err))
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", extract.AttachmentDisposition(filename))
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	_, _ = io.Copy(w, file)
}

func buildHealthData(options HealthOptions) healthData {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	ram := readSystemRAM()
	storage := readStorage()
	cache := cacheState{}
	if options.Cache != nil {
		stats := options.Cache.Stats()
		cache = cacheState{Entries: stats.Entries, BytesUsed: stats.BytesUsed, BytesUsedHuman: humanBytesInt64(stats.BytesUsed)}
	}
	jobs := jobsState{}
	if options.ActiveJobs != nil {
		jobs.Active = options.ActiveJobs()
	}
	deps := map[string]string{}
	for key, value := range options.Dependencies {
		deps[key] = value
	}
	return healthData{
		Status:    "ok",
		StartedAt: startedAt,
		Uptime:    time.Since(startedAt).Round(time.Second).String(),
		Process:   processState{Memory: memoryState{HeapAllocBytes: mem.HeapAlloc, HeapAlloc: humanBytes(mem.HeapAlloc), SysBytes: mem.Sys, Sys: humanBytes(mem.Sys), HeapObjects: mem.HeapObjects}},
		System: systemState{
			RAM:     ram,
			Storage: storage,
			CPU:     cpuState{Cores: runtime.NumCPU(), Name: os.Getenv("PROCESSOR_IDENTIFIER"), Arch: runtime.GOARCH, UsageNote: "cpu usage percentage is not collected in the minimal build"},
		},
		Runtime:      runtimeState{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Goroutines: runtime.NumGoroutine(), GOMAXPROCS: runtime.GOMAXPROCS(0)},
		Jobs:         jobs,
		Cache:        cache,
		TempStorage:  readTempStorage(options.TempDir),
		Dependencies: deps,
	}
}

func readTempStorage(root string) tempStorageState {
	root = strings.TrimSpace(root)
	if root == "" {
		root = os.TempDir()
	}
	tempStorageCache.mu.Lock()
	if tempStorageCache.root == root && time.Now().Before(tempStorageCache.expiresAt) {
		state := tempStorageCache.state
		tempStorageCache.mu.Unlock()
		return state
	}
	tempStorageCache.mu.Unlock()
	info, err := os.Stat(root)
	if err != nil {
		return tempStorageState{Root: root}
	}
	state := tempStorageState{Root: root}
	state.Entries = countTreeEntries(root, info)
	state.BytesUsed = fileTreeSize(root, info)
	state.BytesUsedHuman = humanBytesInt64(state.BytesUsed)
	tempStorageCache.mu.Lock()
	tempStorageCache.root = root
	tempStorageCache.expiresAt = time.Now().Add(5 * time.Second)
	tempStorageCache.state = state
	tempStorageCache.mu.Unlock()
	return state
}

func countTreeEntries(path string, info os.FileInfo) int {
	if info == nil || !info.IsDir() {
		return 0
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return 0
	}
	total := 0
	for _, entry := range entries {
		total++
		childInfo, err := entry.Info()
		if err != nil {
			continue
		}
		total += countTreeEntries(filepath.Join(path, entry.Name()), childInfo)
	}
	return total
}

func fileTreeSize(path string, info os.FileInfo) int64 {
	if info == nil {
		return 0
	}
	if !info.IsDir() {
		return info.Size()
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return 0
	}
	var total int64
	for _, entry := range entries {
		childInfo, err := entry.Info()
		if err != nil {
			continue
		}
		total += fileTreeSize(filepath.Join(path, entry.Name()), childInfo)
	}
	return total
}

func readStorage() storageState {
	wd, err := os.Getwd()
	if err != nil {
		return storageState{}
	}
	root := filepath.VolumeName(wd) + `\`
	if runtime.GOOS != "windows" {
		root = "/"
	}
	total, free := diskUsage(root)
	used := uint64(0)
	if total >= free {
		used = total - free
	}
	return storageState{TotalBytes: total, Total: humanBytes(total), FreeBytes: free, Free: humanBytes(free), UsedBytes: used, Used: humanBytes(used)}
}

func readSystemRAM() storageState {
	total, free := memoryStatus()
	used := uint64(0)
	if total >= free {
		used = total - free
	}
	return storageState{TotalBytes: total, Total: humanBytes(total), FreeBytes: free, Free: humanBytes(free), UsedBytes: used, Used: humanBytes(used)}
}

func humanBytes(value uint64) string {
	return humanBytesFloat(float64(value))
}

func humanBytesInt64(value int64) string {
	if value < 0 {
		value = 0
	}
	return humanBytesFloat(float64(value))
}

func humanBytesFloat(value float64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if unit == 0 {
		return strconv.FormatFloat(value, 'f', 0, 64) + " " + units[unit]
	}
	return strconv.FormatFloat(value, 'f', 2, 64) + " " + units[unit]
}
