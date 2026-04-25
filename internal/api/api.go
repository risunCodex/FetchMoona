package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fetchmoona/internal/api/middleware"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/media"
	"fetchmoona/internal/netutil"
	"fetchmoona/internal/runtimepaths"
	"fetchmoona/internal/storage"
)

var startedAt = time.Now()

const RoutePrefixHeader = "X-Fetchmoona-Route-Prefix"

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
	ActiveCount() int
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
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	if options.Stats == nil {
		options.Stats = newStatsStore()
	}
	statsStore := options.Stats
	mux := http.NewServeMux()
	mux.Handle("GET /health", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeSuccess(w, r, http.StatusOK, buildHealthData(options.Health))
	}))
	mux.Handle("POST /api/v1/extract", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := requireService(service != nil, "extract_service_unavailable", "extract service is not configured"); err != nil {
			writeError(w, r, err)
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
		statsStore.recordExtraction(1)
		writeSuccess(w, r, http.StatusOK, buildExtractResponse(result))
	}))
	mux.Handle("POST /api/v1/download", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := requireService(downloadSvc != nil || mergeSvc != nil || convertSvc != nil, "download_service_unavailable", "download service is not configured"); err != nil {
			writeError(w, r, err)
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
	}))
	mux.Handle("POST /api/v1/convert", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := requireService(convertSvc != nil, "convert_service_unavailable", "convert service is not configured"); err != nil {
			writeError(w, r, err)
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
		result, err := executeConvert(r.Context(), req, convertSvc, options.Security.Guard, options.Security.MaxOutputBytes)
		if err != nil {
			writeError(w, r, err)
			return
		}
		defer os.Remove(result.FilePath)
		statsStore.recordDownload(1)
		serveFileDownload(w, r, result.FilePath, result.Filename, result.ContentType, result.ContentBytes)
	}))
	mux.Handle("POST /api/v1/merge", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := requireService(mergeSvc != nil, "merge_service_unavailable", "merge service is not configured"); err != nil {
			writeError(w, r, err)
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
		result, err := executeMerge(r.Context(), req, mergeSvc, options.Security.Guard, options.Security.MaxOutputBytes, nil)
		if err != nil {
			writeError(w, r, err)
			return
		}
		defer os.Remove(result.FilePath)
		statsStore.recordDownload(1)
		serveFileDownload(w, r, result.FilePath, result.Filename, result.ContentType, result.ContentBytes)
	}))
	mux.Handle("POST /api/v1/jobs", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := requireService(options.Jobs != nil && options.ArtifactStore != nil, "job_service_unavailable", "job service is not configured"); err != nil {
			writeError(w, r, err)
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
		if err := requireService(options.Jobs != nil, "job_service_unavailable", "job service is not configured"); err != nil {
			writeError(w, r, err)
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
	}))
	mux.Handle("GET /api/v1/proxy", handleProxy(options))
	mux.Handle("GET /api/v1/stats", handleStats(statsStore))
	mux.Handle("POST /api/v1/stats/log", handleStatsLog(statsStore))
	return mux
}

func handleSmartDownload(ctx context.Context, req MediaRequest, extractSvc ExtractService, downloadSvc DownloadService, convertSvc ConvertService, mergeSvc MergeService, update func(storage.JobUpdate)) (*smartDownloadResult, error) {
	if shouldUseExtractedAudioPath(req, extractSvc) {
		return handleExtractedAudioDownload(ctx, req, extractSvc, downloadSvc, convertSvc, update)
	}
	if shouldUseConvertPath(req) {
		if convertSvc == nil {
			return nil, extract.WrapCode(extract.KindInternal, "convert_service_unavailable", "convert service is not configured", false, nil)
		}
		result, err := convertSvc.Convert(ctx, media.ConvertRequest{URL: req.URL, Filename: req.Filename, Format: req.Format, AudioOnly: req.AudioOnly, UserAgent: req.UserAgent, CookieHeader: netutil.CookieForSameHost(req.Auth.Cookie, req.URL, req.URL)})
		if err != nil {
			return nil, err
		}
		return &smartDownloadResult{FilePath: result.FilePath, Filename: result.Filename, ContentType: result.ContentType, ContentBytes: result.ContentBytes, SelectionMode: "convert", DownloadMethod: "ffmpeg"}, nil
	}
	if shouldUseMergePath(req, extractSvc) {
		if mergeSvc == nil {
			return nil, extract.WrapCode(extract.KindInternal, "merge_service_unavailable", "merge service is not configured", false, nil)
		}
		result, err := mergeSvc.Merge(ctx, media.MergeRequest{URL: req.URL, Quality: req.Quality, VideoURL: req.VideoURL, AudioURL: req.AudioURL, Filename: req.Filename, Format: req.Format, UserAgent: req.UserAgent, CookieHeader: mergeCookieHeader(req)}, update)
		if err != nil {
			return nil, err
		}
		return &smartDownloadResult{FilePath: result.FilePath, Filename: result.Filename, ContentType: result.ContentType, ContentBytes: result.ContentBytes, SelectionMode: extract.FirstNonEmpty(strings.TrimSpace(result.SelectionMode), "merge"), DownloadMethod: extract.FirstNonEmpty(strings.TrimSpace(result.DownloadMethod), "merge")}, nil
	}
	if downloadSvc == nil {
		return nil, extract.WrapCode(extract.KindInternal, "download_service_unavailable", "download service is not configured", false, nil)
	}
	result, err := downloadSvc.Download(ctx, media.DownloadRequest{URL: req.URL, Filename: req.Filename, Platform: req.Platform, UserAgent: req.UserAgent, CookieHeader: netutil.CookieForSameHost(req.Auth.Cookie, req.URL, req.URL)}, update)
	if err != nil {
		return nil, err
	}
	return &smartDownloadResult{FilePath: result.FilePath, Filename: result.Filename, ContentType: result.ContentType, ContentBytes: result.ContentBytes, SelectionMode: "direct", DownloadMethod: extract.FirstNonEmpty(strings.TrimSpace(result.Method), "direct")}, nil
}

func handleExtractedAudioDownload(ctx context.Context, req MediaRequest, extractSvc ExtractService, downloadSvc DownloadService, convertSvc ConvertService, update func(storage.JobUpdate)) (*smartDownloadResult, error) {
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
		downloaded, err := downloadSvc.Download(ctx, media.DownloadRequest{URL: source.URL, Filename: filename, Platform: result.Platform, UserAgent: req.UserAgent, CookieHeader: netutil.CookieForSameHost(req.Auth.Cookie, req.URL, source.URL), Referer: source.Referer, Origin: source.Origin}, update)
		if err != nil {
			return nil, err
		}
		return &smartDownloadResult{FilePath: downloaded.FilePath, Filename: downloaded.Filename, ContentType: downloaded.ContentType, ContentBytes: downloaded.ContentBytes, SelectionMode: "audio_direct", DownloadMethod: extract.FirstNonEmpty(strings.TrimSpace(downloaded.Method), "direct")}, nil
	}
	converted, err := convertSvc.Convert(ctx, media.ConvertRequest{URL: source.URL, Filename: filename, Format: req.Format, AudioOnly: true, UserAgent: req.UserAgent, CookieHeader: netutil.CookieForSameHost(req.Auth.Cookie, req.URL, source.URL)})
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
	case extract.IsKind(err, extract.KindRateLimited):
		return http.StatusTooManyRequests
	case extract.IsKind(err, extract.KindTimeout):
		return http.StatusGatewayTimeout
	default:
		return http.StatusInternalServerError
	}
}

func mergeCookieHeader(req MediaRequest) string {
	cookie := strings.TrimSpace(req.Auth.Cookie)
	if cookie == "" {
		return ""
	}

	videoURL := strings.TrimSpace(req.VideoURL)
	audioURL := strings.TrimSpace(req.AudioURL)
	if videoURL != "" && audioURL != "" {
		if netutil.SameHost(videoURL, audioURL) {
			return cookie
		}
		return ""
	}
	if videoURL != "" {
		return netutil.CookieForSameHost(cookie, videoURL, videoURL)
	}
	if audioURL != "" {
		return netutil.CookieForSameHost(cookie, audioURL, audioURL)
	}
	if sourceURL := strings.TrimSpace(req.URL); sourceURL != "" {
		return netutil.CookieForSameHost(cookie, sourceURL, sourceURL)
	}
	return ""
}

func cleanupDownloadOutput(path string) {
	cleanPath := filepath.Clean(strings.TrimSpace(path))
	if cleanPath == "" || cleanPath == "." {
		return
	}

	root := filepath.Clean(runtimepaths.Root())
	outputDir := filepath.Clean(filepath.Dir(cleanPath))
	rel, err := filepath.Rel(root, outputDir)
	if err == nil && rel != "" && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		_ = os.RemoveAll(outputDir)
		return
	}

	_ = os.Remove(cleanPath)
}

func serveFileDownload(w http.ResponseWriter, r *http.Request, path, filename, contentType string, size int64) {
	file, err := os.Open(path)
	if err != nil {
		writeError(w, r, extract.WrapCode(extract.KindInternal, "artifact_open_failed", "failed to open output file", false, err))
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		writeError(w, r, extract.WrapCode(extract.KindInternal, "artifact_stat_failed", "failed to inspect output file", false, err))
		return
	}
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", extract.AttachmentDisposition(filename))
	http.ServeContent(w, r, filename, info.ModTime(), file)
}
