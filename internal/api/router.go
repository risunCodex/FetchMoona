package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fetchmoona/internal/api/middleware"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/httputil"
	"fetchmoona/internal/media"
	"fetchmoona/internal/outbound"
	"fetchmoona/internal/storage"
	"fetchmoona/internal/usage"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type serverContextKey string

const contextKeyResolvedPlatform serverContextKey = "resolved_platform"
const contextKeyRequestBodyMetadata serverContextKey = "request_body_metadata"
const contextKeyUsageCapture serverContextKey = "usage_capture"
const maxUsageMetadataBodyBytes = 1 << 20

type requestBodyMetadata struct {
	platform string
	cookie   string
}

type usageCapture struct {
	resolvedPlatform string
}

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
	Availability               usage.ServiceReader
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
	Create(ctx context.Context, jobType string, priority storage.Priority, runner storage.JobRunner) (*storage.Job, error)
	Get(id string) (*storage.Job, error)
	Artifact(id string) (*storage.Job, *storage.Artifact, error)
	Cancel(ctx context.Context, id string) error
	ActiveCount() int
	ActiveJobs() []*storage.Job
	FindRunningJob(dedupKey string) (string, bool)
	RegisterDedup(dedupKey, jobID string)
}

type ArtifactStore interface {
	SaveFile(srcPath, filename, contentType string, size int64) (*storage.Artifact, error)
}

type URLGuard interface {
	Validate(ctx context.Context, rawURL string) (*url.URL, error)
	ValidateForPlatform(ctx context.Context, rawURL, platform string) (*url.URL, error)
}

func NewRouter(logger *slog.Logger, service ExtractService, downloadSvc DownloadService, convertSvc ConvertService, mergeSvc MergeService, options RouterOptions) http.Handler {
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	return middleware.Chain(NewMux(logger, service, downloadSvc, convertSvc, mergeSvc, options), middleware.RequestID(), middleware.Logging(logger), middleware.Recover(logger))
}

func NewMux(logger *slog.Logger, service ExtractService, downloadSvc DownloadService, convertSvc ConvertService, mergeSvc MergeService, options RouterOptions) *http.ServeMux {
	_ = logger
	if options.Stats == nil {
		options.Stats = newStatsStore()
	}
	statsStore := options.Stats
	mediaRateLimit := func(handler http.Handler) http.Handler {
		if options.MediaLimiter == nil {
			return handler
		}
		return middleware.RateLimit(options.MediaLimiter, nil)(handler)
	}
	jobRateLimit := func(handler http.Handler) http.Handler {
		if options.JobLimiter == nil {
			return handler
		}
		return middleware.RateLimit(options.JobLimiter, nil)(handler)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /health", jobRateLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeHealth(w, r, options.Health)
	})))
	mux.Handle("GET /healthz/live", jobRateLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSuccess(w, r, http.StatusOK, map[string]string{"status": "ok"})
	})))
	mux.Handle("GET /healthz/ready", jobRateLimit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if options.ReadyFn != nil && !options.ReadyFn() {
			writeSuccess(w, r, http.StatusServiceUnavailable, map[string]string{"status": "not_ready"})
			return
		}
		writeSuccess(w, r, http.StatusOK, map[string]string{"status": "ok"})
	})))
	registerAPI := func(prefix string, includeProxy bool, actionLabel string) {
		withAction := func(action string, handler http.HandlerFunc) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx := middleware.WithRouteAction(r.Context(), action)
				handler(w, r.WithContext(ctx))
			})
		}
		withUsage := func(action string, platformFromRequest func(*http.Request) string, handler http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				capture := &usageCapture{}
				ctx := middleware.WithRouteAction(r.Context(), action)
				ctx = context.WithValue(ctx, contextKeyUsageCapture, capture)
				r = r.WithContext(ctx)
				r = withRequestBodyMetadata(r)
				platformRequested := platformFromRequest(r)
				cookieHeader := strings.TrimSpace(firstCookieHeader(r))
				recorder := &usageRecorder{ResponseWriter: w, status: http.StatusOK}
				handler.ServeHTTP(recorder, r)
				r = r.WithContext(middleware.WithResponseMetrics(r.Context(), recorder.status, recorder.bytes))
				success := recorder.status >= 200 && recorder.status < 400
				failureCode := ""
				if !success {
					failureCode = "http_error"
				}
				emitUsageEvent(
					r,
					options,
					success,
					recorder.status,
					failureCode,
					platformRequested,
					recorder.bytes,
					cookieHeader,
				)
			})
		}
		mux.Handle("POST "+prefix+"/extract", mediaRateLimit(withUsage(actionLabel+"_extract", noPlatform, withAction(actionLabel+"_extract", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := requireService(service != nil, "extract_service_unavailable", "extract service is not configured"); err != nil {
				writeError(w, r, err)
				return
			}
			req, err := decodeExtractRequest(r)
			if err != nil {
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
			if blockIfPlatformDisabled(w, r, options, result.Platform) {
				return
			}
			if capture := usageCaptureFromContext(r.Context()); capture != nil {
				capture.resolvedPlatform = strings.TrimSpace(result.Platform)
			}
			r = r.WithContext(context.WithValue(r.Context(), contextKeyResolvedPlatform, strings.TrimSpace(result.Platform)))
			statsStore.recordExtraction(1)
			writeSuccess(w, r, http.StatusOK, buildExtractResponse(result))
		})))))
		mux.Handle("POST "+prefix+"/download", mediaRateLimit(withUsage(actionLabel+"_download", platformFromBody, withAction(actionLabel+"_download", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := requireService(downloadSvc != nil || mergeSvc != nil || convertSvc != nil, "download_service_unavailable", "download service is not configured"); err != nil {
				writeError(w, r, err)
				return
			}
			req, err := decodeMediaRequest(r)
			if err != nil {
				writeError(w, r, err)
				return
			}
			if err := validateMediaRequestURLs(r.Context(), options.Security.Guard, req.URL, req.VideoURL, req.AudioURL, req.Platform); err != nil {
				writeError(w, r, err)
				return
			}
			if shouldRespondAsync(r, req, options) {
				jobReq := JobRequest{Type: "download", MediaRequest: req}
				job, dedup, err := createAsyncJob(r.Context(), options, service, downloadSvc, convertSvc, mergeSvc, jobReq, jobPriorityFromContext(r.Context()))
				if err != nil {
					writeError(w, r, err)
					return
				}
				writeSuccess(w, r, http.StatusAccepted, map[string]any{"mode": "async", "job": buildJobResponse(job, prefix, dedup)})
				return
			}

			// If it's a direct media URL and sync request, stream it directly to browser
			if looksLikeDirectMediaURL(req.URL) {
				filename := extract.SanitizeFilename(req.Filename, filepath.Base(strings.TrimSpace(req.URL)))
				streamMedia(w, r, options, req.URL, filename, req.UserAgent, req.Auth.Cookie, req.Referer, req.Origin)
				return
			}

			result, err := handleSmartDownload(r.Context(), req, service, downloadSvc, convertSvc, mergeSvc, nil)
			if err != nil {
				writeError(w, r, err)
				return
			}
			if err := validateOutputSize(result.ContentBytes, options.Security.MaxOutputBytes); err != nil {
				cleanupDownloadOutput(result.FilePath)
				writeError(w, r, err)
				return
			}
			defer cleanupDownloadOutput(result.FilePath)
			if strings.TrimSpace(result.SelectionMode) != "" {
				w.Header().Set("X-Fetchmoona-Mode", result.SelectionMode)
			}
			if strings.TrimSpace(result.DownloadMethod) != "" {
				w.Header().Set("X-Fetchmoona-Downloader", result.DownloadMethod)
			}
			statsStore.recordDownload(1)
			serveFileDownload(w, r, result.FilePath, result.Filename, result.ContentType, result.ContentBytes)
		})))))
		mux.Handle("POST "+prefix+"/convert", mediaRateLimit(withUsage(actionLabel+"_convert", platformFromBody, withAction(actionLabel+"_convert", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := requireService(convertSvc != nil, "convert_service_unavailable", "convert service is not configured"); err != nil {
				writeError(w, r, err)
				return
			}
			req, err := decodeMediaRequest(r)
			if err != nil {
				writeError(w, r, err)
				return
			}
			result, err := executeConvert(r.Context(), req, convertSvc, options.Security.Guard, options.Security.MaxOutputBytes)
			if err != nil {
				writeError(w, r, err)
				return
			}
			defer os.Remove(result.FilePath)
			statsStore.recordDownload(1)
			serveFileDownload(w, r, result.FilePath, result.Filename, result.ContentType, result.ContentBytes)
		})))))
		mux.Handle("POST "+prefix+"/merge", mediaRateLimit(withUsage(actionLabel+"_merge", platformFromBody, withAction(actionLabel+"_merge", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := requireService(mergeSvc != nil, "merge_service_unavailable", "merge service is not configured"); err != nil {
				writeError(w, r, err)
				return
			}
			req, err := decodeMediaRequest(r)
			if err != nil {
				writeError(w, r, err)
				return
			}
			result, err := executeMerge(r.Context(), req, mergeSvc, options.Security.Guard, options.Security.MaxOutputBytes, nil)
			if err != nil {
				writeError(w, r, err)
				return
			}
			defer os.RemoveAll(filepath.Dir(result.FilePath))
			statsStore.recordDownload(1)
			serveFileDownload(w, r, result.FilePath, result.Filename, result.ContentType, result.ContentBytes)
		})))))
		mux.Handle("POST "+prefix+"/jobs", jobRateLimit(withUsage(actionLabel+"_jobs_create", platformFromBody, withAction(actionLabel+"_jobs_create", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := requireService(options.Jobs != nil && options.ArtifactStore != nil, "job_service_unavailable", "job service is not configured"); err != nil {
				writeError(w, r, err)
				return
			}
			jobReq, err := decodeJobRequest(r)
			if err != nil {
				writeError(w, r, err)
				return
			}
			job, dedup, err := createAsyncJob(r.Context(), options, service, downloadSvc, convertSvc, mergeSvc, jobReq, jobPriorityFromContext(r.Context()))
			if err != nil {
				writeError(w, r, err)
				return
			}
			writeSuccess(w, r, http.StatusAccepted, buildJobResponse(job, prefix, dedup))
		})))))
		mux.Handle("GET "+prefix+"/jobs/{id}", jobRateLimit(withUsage(actionLabel+"_jobs_get", noPlatform, withAction(actionLabel+"_jobs_get", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := requireService(options.Jobs != nil, "job_service_unavailable", "job service is not configured"); err != nil {
				writeError(w, r, err)
				return
			}
			job, err := options.Jobs.Get(r.PathValue("id"))
			if err != nil {
				writeError(w, r, extract.WrapCode(extract.KindInvalidInput, "job_not_found", "job not found", false, err))
				return
			}
			writeSuccess(w, r, http.StatusOK, buildJobResponse(job, prefix, false))
		})))))
		mux.Handle("DELETE "+prefix+"/jobs/{id}", jobRateLimit(withUsage(actionLabel+"_jobs_delete", noPlatform, withAction(actionLabel+"_jobs_delete", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := requireService(options.Jobs != nil, "job_service_unavailable", "job service is not configured"); err != nil {
				writeError(w, r, err)
				return
			}
			id := r.PathValue("id")
			if err := options.Jobs.Cancel(r.Context(), id); err != nil {
				writeError(w, r, extract.WrapCode(extract.KindInvalidInput, "job_not_found", "job not found", false, err))
				return
			}
			writeSuccess(w, r, http.StatusOK, map[string]string{"id": id, "state": storage.StateCancelled})
		})))))
		mux.Handle("GET "+prefix+"/jobs/{id}/artifact", jobRateLimit(withUsage(actionLabel+"_jobs_artifact", noPlatform, withAction(actionLabel+"_jobs_artifact", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := requireService(options.Jobs != nil, "job_service_unavailable", "job service is not configured"); err != nil {
				writeError(w, r, err)
				return
			}
			_, artifact, err := options.Jobs.Artifact(r.PathValue("id"))
			if err != nil || artifact == nil {
				writeError(w, r, extract.WrapCode(extract.KindInvalidInput, "artifact_missing", "artifact is unavailable", false, err))
				return
			}
			statsStore.recordDownload(1)
			serveFileDownload(w, r, artifact.Path, artifact.Filename, artifact.ContentType, artifact.ContentBytes)
		})))))
		if includeProxy {
			mux.Handle("GET "+prefix+"/proxy", mediaRateLimit(withUsage(actionLabel+"_proxy", noPlatform, withAction(actionLabel+"_proxy", handleProxy(options)))))
		}
		mux.Handle("GET "+prefix+"/stats", jobRateLimit(withUsage(actionLabel+"_stats_get", noPlatform, withAction(actionLabel+"_stats_get", handleStats(statsStore)))))
		mux.Handle("POST "+prefix+"/stats/log", jobRateLimit(withUsage(actionLabel+"_stats_log", noPlatform, withAction(actionLabel+"_stats_log", handleStatsLog(statsStore)))))
	}
	registerAPI("/api/v1", true, middleware.ChannelAPI)
	registerAPI("/api/v1/web", true, middleware.ChannelWeb)
	return mux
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

type extractResponseData struct {
	URL            string             `json:"url"`
	Platform       string             `json:"platform"`
	ExtractProfile string             `json:"extract_profile,omitempty"`
	ContentType    string             `json:"content_type"`
	Title          string             `json:"title,omitempty"`
	Author         extract.Author     `json:"author,omitempty"`
	Engagement     extract.Engagement `json:"engagement,omitempty"`
	Filename       string             `json:"filename,omitempty"`
	ThumbnailURL   string             `json:"thumbnail_url,omitempty"`
	Visibility     string             `json:"visibility,omitempty"`
	FileSizeBytes  int64              `json:"file_size_bytes,omitempty"`
	Media          []mediaItemResp    `json:"media"`
}

type mediaItemResp struct {
	Index         int          `json:"index"`
	Type          string       `json:"type"`
	Filename      string       `json:"filename,omitempty"`
	ThumbnailURL  string       `json:"thumbnail_url,omitempty"`
	FileSizeBytes int64        `json:"file_size_bytes,omitempty"`
	Sources       []sourceResp `json:"sources"`
}

type sourceResp struct {
	Quality       string                `json:"quality,omitempty"`
	URL           string                `json:"url"`
	MIMEType      string                `json:"mime_type,omitempty"`
	Width         int                   `json:"width,omitempty"`
	Height        int                   `json:"height,omitempty"`
	FileSizeBytes int64                 `json:"file_size_bytes,omitempty"`
	StreamProfile extract.StreamProfile `json:"stream_profile,omitempty"`
	IsProgressive bool                  `json:"is_progressive"`
	NeedsMerge    bool                  `json:"needs_merge"`
}

type jobResponseData struct {
	ID              string            `json:"id"`
	Type            string            `json:"type"`
	State           string            `json:"state"`
	Message         string            `json:"message,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
	SelectedFormats []string          `json:"selected_formats,omitempty"`
	Artifact        *storage.Artifact `json:"artifact,omitempty"`
	Error           *storage.JobError `json:"error,omitempty"`
	StatusURL       string            `json:"status_url"`
	ArtifactURL     string            `json:"artifact_url"`
	Deduplicated    bool              `json:"deduplicated,omitempty"`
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
	payload, _ := json.Marshal(value)
	_, _ = w.Write(append(payload, '\n'))
}

func blockIfPlatformDisabled(w http.ResponseWriter, r *http.Request, options RouterOptions, platform string) bool {
	if !isWebPlatformPolicyRequest(r) || options.Availability == nil {
		return false
	}
	normalized := strings.TrimSpace(strings.ToLower(platform))
	if normalized == "" || !options.Availability.IsPlatformBlocked(r.Context(), normalized) {
		return false
	}
	writePlatformBlocked(w, normalized)
	return true
}

func isWebPlatformPolicyRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(r.URL.Path), "/api/v1/web/")
}

func writePlatformBlocked(w http.ResponseWriter, platform string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success":          false,
		"response_time_ms": 0,
		"error": map[string]any{
			"kind":    "maintenance",
			"code":    "platform_disabled",
			"message": "Platform temporarily unavailable by policy",
			"detail": map[string]any{
				"platform": platform,
			},
		},
	})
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

type usageRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (r *usageRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *usageRecorder) Write(data []byte) (int, error) {
	written, err := r.ResponseWriter.Write(data)
	r.bytes += int64(written)
	return written, err
}

func (r *usageRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func emitUsageEvent(r *http.Request, options RouterOptions, success bool, status int, failureCode string, platformRequested string, bytesOut int64, cookieHeader string) {
	if options.Usage == nil || r == nil {
		return
	}
	channel := middleware.ChannelFromContext(r.Context())
	actorType := middleware.ActorTypeFromContext(r.Context())
	if channel == "" {
		if strings.HasPrefix(r.URL.Path, "/api/v1/web/") {
			channel = middleware.ChannelWeb
		} else {
			channel = middleware.ChannelAPI
		}
	}
	if actorType == "" {
		actorType = middleware.ActorAnonymous
	}
	action := middleware.RouteActionFromContext(r.Context())
	if action == "" {
		action = "unknown"
	}
	duration := responseTimeMS(r)
	if duration < 0 {
		duration = 0
	}
	ipHash := hashValue(httputil.ClientIP(r))
	uaHash := hashValue(r.UserAgent())
	if channel == middleware.ChannelAPI {
		bytesOut = 0
	}

	_ = options.Usage.RecordUsage(r.Context(), usage.Event{
		RequestID:         middleware.FromContext(r.Context()),
		Channel:           channel,
		ActorType:         actorType,
		UserID:            middleware.UserIDFromContext(r.Context()),
		APIKeyID:          middleware.APIKeyIDFromContext(r.Context()),
		Action:            action,
		Route:             r.URL.Path,
		PlatformRequested: strings.TrimSpace(platformRequested),
		PlatformResolved:  strings.TrimSpace(resolvedPlatformFromContext(r.Context())),
		CookieUsed:        strings.TrimSpace(cookieHeader) != "",
		HTTPStatus:        status,
		Success:           success,
		FailureCode:       strings.TrimSpace(failureCode),
		DurationMS:        duration,
		BytesOut:          bytesOut,
		IPHash:            ipHash,
		UAHash:            uaHash,
		CreatedAt:         time.Now().UTC(),
	})
}

func hashValue(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hashPrefix(sum[:], 12)
}

func hashPrefix(value []byte, bytes int) string {
	if len(value) == 0 {
		return ""
	}
	if bytes <= 0 || bytes > len(value) {
		bytes = len(value)
	}
	return fmt.Sprintf("%x", value[:bytes])
}

func platformFromBody(r *http.Request) string {
	if r == nil {
		return ""
	}
	meta := requestBodyMetadataFromContext(r.Context())
	if meta == nil {
		r = withRequestBodyMetadata(r)
		meta = requestBodyMetadataFromContext(r.Context())
	}
	if meta == nil {
		return ""
	}
	return strings.TrimSpace(meta.platform)
}

func firstCookieHeader(r *http.Request) string {
	if r == nil {
		return ""
	}
	meta := requestBodyMetadataFromContext(r.Context())
	if meta == nil {
		r = withRequestBodyMetadata(r)
		meta = requestBodyMetadataFromContext(r.Context())
	}
	if meta == nil {
		return ""
	}
	return strings.TrimSpace(meta.cookie)
}

func withRequestBodyMetadata(r *http.Request) *http.Request {
	if r == nil {
		return r
	}
	if requestBodyMetadataFromContext(r.Context()) != nil {
		return r
	}

	metadata := &requestBodyMetadata{}
	if r.Body != nil {
		// Read the entire body to preserve it for downstream handlers.
		// We only parse metadata from the first maxUsageMetadataBodyBytes,
		// but we must restore the complete body.
		raw, err := io.ReadAll(r.Body)
		if err == nil && len(raw) <= maxUsageMetadataBodyBytes {
			parseUsageMetadata(raw, metadata)
		}
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(raw))
	}

	ctx := context.WithValue(r.Context(), contextKeyRequestBodyMetadata, metadata)
	return r.WithContext(ctx)
}

func requestBodyMetadataFromContext(ctx context.Context) *requestBodyMetadata {
	value, _ := ctx.Value(contextKeyRequestBodyMetadata).(*requestBodyMetadata)
	return value
}

func parseUsageMetadata(raw []byte, metadata *requestBodyMetadata) {
	if metadata == nil || len(raw) == 0 || len(raw) > maxUsageMetadataBodyBytes {
		return
	}

	var payload struct {
		Platform string `json:"platform"`
		Auth     struct {
			Cookie string `json:"cookie"`
		} `json:"auth"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return
	}

	metadata.platform = strings.TrimSpace(payload.Platform)
	metadata.cookie = strings.TrimSpace(payload.Auth.Cookie)
}

func noPlatform(_ *http.Request) string {
	return ""
}

func resolvedPlatformFromContext(ctx context.Context) string {
	if capture := usageCaptureFromContext(ctx); capture != nil {
		if resolved := strings.TrimSpace(capture.resolvedPlatform); resolved != "" {
			return resolved
		}
	}
	value, _ := ctx.Value(contextKeyResolvedPlatform).(string)
	return strings.TrimSpace(value)
}

func usageCaptureFromContext(ctx context.Context) *usageCapture {
	value, _ := ctx.Value(contextKeyUsageCapture).(*usageCapture)
	return value
}

func buildExtractResponse(result *extract.Result) extractResponseData {
	if result == nil {
		return extractResponseData{}
	}
	out := extractResponseData{
		URL:            strings.TrimSpace(result.SourceURL),
		Platform:       strings.TrimSpace(result.Platform),
		ExtractProfile: strings.TrimSpace(result.ExtractProfile),
		ContentType:    strings.TrimSpace(result.ContentType),
		Title:          strings.TrimSpace(result.Title),
		Author:         result.Author,
		Engagement:     result.Engagement,
		Filename:       strings.TrimSpace(result.Filename),
		ThumbnailURL:   primaryThumbnailURL(result),
		Visibility:     strings.TrimSpace(result.Visibility),
		FileSizeBytes:  result.FileSizeBytes,
	}
	out.Media = filterAndMapMedia(result.Media)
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

func filterAndMapMedia(items []extract.MediaItem) []mediaItemResp {
	filtered := make([]mediaItemResp, 0, len(items))
	for _, item := range items {
		sources := make([]sourceResp, 0, len(item.Sources))
		itemTotal := int64(0)
		for _, source := range item.Sources {
			if source.FileSizeBytes < 0 {
				continue
			}
			sources = append(sources, sourceResp{
				Quality:       displaySourceQuality(source),
				URL:           source.URL,
				MIMEType:      source.MIMEType,
				Width:         source.Width,
				Height:        source.Height,
				FileSizeBytes: source.FileSizeBytes,
				StreamProfile: source.StreamProfile,
				IsProgressive: source.IsProgressive,
				NeedsMerge:    (source.HasVideo && !source.HasAudio) || source.StreamProfile == extract.StreamProfileVideoOnlyAdaptive,
			})
			itemTotal += source.FileSizeBytes
		}
		if len(sources) == 0 {
			continue
		}
		filtered = append(filtered, mediaItemResp{
			Index:         item.Index,
			Type:          item.Type,
			Filename:      item.Filename,
			ThumbnailURL:  item.ThumbnailURL,
			FileSizeBytes: itemTotal,
			Sources:       sources,
		})
	}
	return filtered
}

func displaySourceQuality(source extract.MediaSource) string {
	if source.Width > 0 && source.Height > 0 {
		base := strconv.Itoa(source.Width) + "x" + strconv.Itoa(source.Height)
		switch {
		case source.Height >= 2160:
			return base + " (4K)"
		case source.Height >= 1440:
			return base + " (2K)"
		case source.Height >= 1080:
			return base + " (FHD)"
		case source.Height >= 720:
			return base + " (HD)"
		case source.Height >= 480:
			return base + " (SD)"
		default:
			return base
		}
	}
	quality := strings.TrimSpace(source.Quality)
	if quality == "" {
		return quality
	}
	if normalized := normalizeDisplayQuality(quality); normalized != "" {
		return normalized
	}
	return quality
}

func normalizeDisplayQuality(quality string) string {
	q := strings.ToLower(strings.TrimSpace(quality))
	switch {
	case strings.Contains(q, "2160") || strings.Contains(q, "4k"):
		return "4K"
	case strings.Contains(q, "1440") || strings.Contains(q, "2k"):
		return "2K"
	case strings.Contains(q, "1080") || strings.Contains(q, "fhd"):
		return "FHD"
	case strings.Contains(q, "720") || strings.Contains(q, "hd"):
		return "HD"
	case strings.Contains(q, "480") || strings.Contains(q, "sd"):
		return "SD"
	case strings.Contains(q, "360"):
		return "360p"
	case strings.Contains(q, "240"):
		return "240p"
	case strings.Contains(q, "144"):
		return "144p"
	case strings.Contains(q, "audio") || strings.Contains(q, "mp3"):
		return "Audio"
	default:
		return ""
	}
}
