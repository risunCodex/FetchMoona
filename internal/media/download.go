package media

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"fetchmoona/internal/api/middleware"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/outbound"
	"fetchmoona/internal/runtimepaths"
)

type DownloadRequest struct {
	URL          string
	Filename     string
	Platform     string
	UserAgent    string
	CookieHeader string
	Referer      string
	Origin       string
	TempRoot     string
}

type DownloadResult struct {
	FilePath     string
	Filename     string
	ContentType  string
	ContentBytes int64
	Method       string
}

type PreflightResult struct {
	ContentType string
	FinalURL    string
}

type Downloader struct {
	client    *outbound.Client
	aria2Path string
	ytdlpPath string
	logger    *slog.Logger
	maxBytes  int64
}

func NewDownloader(client *outbound.Client, maxBytes int64, ytdlpBinary string, loggers ...*slog.Logger) *Downloader {
	aria2Path, _ := exec.LookPath("aria2c")
	ytdlpPath := strings.TrimSpace(ytdlpBinary)
	if ytdlpPath == "" {
		ytdlpPath = resolveBinary("yt-dlp", "yt-dlp.exe")
	} else if resolved, _ := exec.LookPath(ytdlpPath); resolved != "" {
		ytdlpPath = resolved
	}
	return &Downloader{client: client, aria2Path: aria2Path, ytdlpPath: ytdlpPath, logger: newDownloadLogger(loggers...), maxBytes: maxBytes}
}

func (s *Downloader) Download(ctx context.Context, req DownloadRequest) (*DownloadResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	targetURL := strings.TrimSpace(req.URL)
	if targetURL == "" {
		return nil, extract.WrapCode(extract.KindInvalidInput, "download_url_required", "url is required", false, nil)
	}
	s.log(ctx, slog.LevelInfo, "download_stage", slog.String("stage", "start"), slog.String("url", targetURL), slog.String("platform", strings.TrimSpace(req.Platform)))
	filename := sanitizeFilename(req.Filename, targetURL)
	if s.shouldPreferYTDLP(targetURL) {
		s.log(ctx, slog.LevelInfo, "download_stage", slog.String("stage", "ytdlp_direct_attempt"), slog.String("url", targetURL))
		result, err := s.downloadWithYTDLP(ctx, req, filename)
		if err == nil {
			s.log(ctx, slog.LevelInfo, "download_stage", slog.String("stage", "ytdlp_direct_completed"), slog.String("url", targetURL), slog.Int64("bytes", result.ContentBytes))
			return result, nil
		}
		s.log(ctx, slog.LevelWarn, "download_stage", slog.String("stage", "ytdlp_direct_failed"), slog.String("url", targetURL), slog.String("error", err.Error()))
		return nil, err
	}
	if s.aria2Path != "" {
		s.log(ctx, slog.LevelInfo, "download_stage", slog.String("stage", "aria2_attempt"), slog.String("url", targetURL))
		result, err := s.downloadWithAria2(ctx, req, filename)
		if err == nil {
			s.log(ctx, slog.LevelInfo, "download_stage", slog.String("stage", "aria2_completed"), slog.String("url", targetURL), slog.Int64("bytes", result.ContentBytes))
			return result, nil
		}
		s.log(ctx, slog.LevelWarn, "download_stage", slog.String("stage", "aria2_failed"), slog.String("url", targetURL), slog.String("error", err.Error()))
	}
	s.log(ctx, slog.LevelInfo, "download_stage", slog.String("stage", "direct_attempt"), slog.String("url", targetURL))
	result, err := s.downloadDirect(ctx, req, filename)
	if err == nil {
		return result, nil
	}
	if s.shouldFallbackToYTDLP(targetURL, err) {
		s.log(ctx, slog.LevelWarn, "download_stage", slog.String("stage", "ytdlp_direct_attempt"), slog.String("url", targetURL))
		fallback, fallbackErr := s.downloadWithYTDLP(ctx, req, filename)
		if fallbackErr == nil {
			s.log(ctx, slog.LevelInfo, "download_stage", slog.String("stage", "ytdlp_direct_completed"), slog.String("url", targetURL), slog.Int64("bytes", fallback.ContentBytes))
			return fallback, nil
		}
		s.log(ctx, slog.LevelWarn, "download_stage", slog.String("stage", "ytdlp_direct_failed"), slog.String("url", targetURL), slog.String("error", fallbackErr.Error()))
	}
	return nil, err
}

func (s *Downloader) Preflight(ctx context.Context, req DownloadRequest) (*PreflightResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if s == nil || s.client == nil {
		return nil, extract.WrapCode(extract.KindInternal, "downloader_unavailable", "downloader is unavailable", false, nil)
	}
	headers := buildHeaders(req)
	headers["Range"] = "bytes=0-0"
	headers["Accept"] = "*/*"
	resp, err := s.client.Get(ctx, req.URL, headers)
	if err != nil {
		return nil, extract.WrapCode(extract.KindUpstreamFailure, "download_preflight_failed", "download preflight failed", true, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, extract.WrapCode(extract.KindUpstreamFailure, "download_preflight_status", fmt.Sprintf("upstream returned status %d", resp.StatusCode), resp.StatusCode >= http.StatusInternalServerError, nil)
	}
	contentType := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if strings.Contains(contentType, "text/html") || strings.Contains(contentType, "application/json") {
		return nil, extract.WrapCode(extract.KindUpstreamFailure, "download_preflight_invalid_content", "upstream did not return media content", true, nil)
	}
	finalURL := req.URL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	if err := s.client.ValidateURL(ctx, finalURL); err != nil {
		return nil, extract.WrapCode(extract.KindUpstreamFailure, "download_preflight_redirect_invalid", "redirected media URL failed validation", false, err)
	}
	return &PreflightResult{ContentType: contentType, FinalURL: finalURL}, nil
}

func (s *Downloader) DownloadPair(ctx context.Context, videoReq DownloadRequest, audioReq DownloadRequest) (*DownloadResult, *DownloadResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type pairResult struct {
		kind   string
		result *DownloadResult
		err    error
	}
	results := make(chan pairResult, 2)
	var wg sync.WaitGroup

	start := func(kind string, req DownloadRequest) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := s.Download(ctx, req)
			results <- pairResult{kind: kind, result: result, err: err}
		}()
	}

	start("video", videoReq)
	start("audio", audioReq)

	go func() {
		wg.Wait()
		close(results)
	}()

	var videoResult *DownloadResult
	var audioResult *DownloadResult
	for result := range results {
		if result.err != nil {
			cancel()
			if videoResult != nil {
				_ = cleanupResult(videoResult)
			}
			if audioResult != nil {
				_ = cleanupResult(audioResult)
			}
			return nil, nil, result.err
		}
		if result.kind == "video" {
			videoResult = result.result
		} else {
			audioResult = result.result
		}
	}
	if videoResult == nil || audioResult == nil {
		if videoResult != nil {
			_ = cleanupResult(videoResult)
		}
		if audioResult != nil {
			_ = cleanupResult(audioResult)
		}
		return nil, nil, extract.WrapCode(extract.KindDownloadFailed, "download_pair_incomplete", "failed to download media pair", true, nil)
	}
	return videoResult, audioResult, nil
}

func (s *Downloader) downloadDirect(ctx context.Context, req DownloadRequest, filename string) (*DownloadResult, error) {
	headers := buildHeaders(req)
	resp, err := s.client.Get(ctx, req.URL, headers)
	if err != nil {
		s.log(ctx, slog.LevelWarn, "download_stage", slog.String("stage", "direct_failed"), slog.String("url", req.URL), slog.String("error", err.Error()))
		return nil, extract.WrapCode(extract.KindUpstreamFailure, "download_request_failed", "download request failed", true, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= http.StatusBadRequest {
		s.log(ctx, slog.LevelWarn, "download_stage", slog.String("stage", "direct_upstream_status"), slog.String("url", req.URL), slog.Int("status", resp.StatusCode))
		return nil, extract.WrapCode(extract.KindUpstreamFailure, "download_upstream_status", fmt.Sprintf("upstream returned status %d", resp.StatusCode), resp.StatusCode >= http.StatusInternalServerError, nil)
	}
	downloadRoot, err := ensureDownloadRoot(req.TempRoot)
	if err != nil {
		return nil, extract.WrapCode(extract.KindInternal, "download_temp_create_failed", "failed to create temp file", false, err)
	}
	tmpDir, err := os.MkdirTemp(downloadRoot, "download-*")
	if err != nil {
		return nil, extract.WrapCode(extract.KindInternal, "download_temp_create_failed", "failed to create temp file", false, err)
	}
	file, err := os.Create(filepath.Join(tmpDir, filepath.Base(filename)))
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, extract.WrapCode(extract.KindInternal, "download_temp_create_failed", "failed to create temp file", false, err)
	}
	if length := resp.ContentLength; s.maxBytes > 0 && length > s.maxBytes {
		_ = file.Close()
		_ = os.RemoveAll(tmpDir)
		return nil, extract.WrapCode(extract.KindDownloadFailed, "download_too_large", "download exceeds configured size limit", false, nil)
	}
	defer file.Close()
	reader := io.Reader(resp.Body)
	if s.maxBytes > 0 {
		reader = &io.LimitedReader{R: resp.Body, N: s.maxBytes + 1}
	}
	written, err := io.Copy(file, reader)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		s.log(ctx, slog.LevelWarn, "download_stage", slog.String("stage", "save_failed"), slog.String("url", req.URL), slog.String("error", err.Error()))
		return nil, extract.WrapCode(extract.KindDownloadFailed, "download_save_failed", "failed to save download", true, err)
	}
	if s.maxBytes > 0 && written > s.maxBytes {
		_ = os.RemoveAll(tmpDir)
		return nil, extract.WrapCode(extract.KindDownloadFailed, "download_too_large", "download exceeds configured size limit", false, nil)
	}
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if contentType == "" || contentType == "application/octet-stream" {
		contentType = detectContentType(file.Name(), filename)
	}
	s.log(ctx, slog.LevelInfo, "download_stage", slog.String("stage", "completed"), slog.String("url", req.URL), slog.Int64("bytes", written), slog.String("content_type", contentType))
	return &DownloadResult{FilePath: file.Name(), Filename: filename, ContentType: contentType, ContentBytes: written, Method: "direct"}, nil
}

func (s *Downloader) downloadWithAria2(ctx context.Context, req DownloadRequest, filename string) (*DownloadResult, error) {
	ariaRoot, err := ensureDownloadRoot(req.TempRoot)
	if err != nil {
		return nil, err
	}
	tmpDir, err := os.MkdirTemp(ariaRoot, "aria2-*")
	if err != nil {
		return nil, err
	}
	outName := filepath.Base(filename)
	args := []string{"--check-certificate=true", "--allow-overwrite=true", "--auto-file-renaming=false", "--summary-interval=0", "--console-log-level=warn", "--max-tries=4", "--retry-wait=2", "--timeout=30", "--connect-timeout=10", "--split=16", "--max-connection-per-server=16", "--min-split-size=1M", "--file-allocation=none", "--dir", tmpDir, "--out", outName}
	for key, value := range buildHeaders(req) {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(value) == "" {
			continue
		}
		args = append(args, "--header", key+": "+value)
	}
	args = append(args, "--", req.URL)
	cmd := exec.CommandContext(ctx, s.aria2Path, args...)
	cmd.Env = downloadMinimalEnv()
	if output, err := cmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("aria2c failed: %s", strings.TrimSpace(string(output)))
	}
	path := filepath.Join(tmpDir, outName)
	info, err := os.Stat(path)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	if s.maxBytes > 0 && info.Size() > s.maxBytes {
		_ = os.RemoveAll(tmpDir)
		return nil, extract.WrapCode(extract.KindDownloadFailed, "download_too_large", "download exceeds configured size limit", false, nil)
	}
	return &DownloadResult{FilePath: path, Filename: filename, ContentType: detectContentType(path, filename), ContentBytes: info.Size(), Method: "aria2"}, nil
}

func (s *Downloader) downloadWithYTDLP(ctx context.Context, req DownloadRequest, filename string) (*DownloadResult, error) {
	if s.ytdlpPath == "" {
		return nil, extract.WrapCode(extract.KindInternal, "ytdlp_unavailable", "yt-dlp is unavailable", false, nil)
	}
	root, err := ensureDownloadRoot(req.TempRoot)
	if err != nil {
		return nil, err
	}
	tmpDir, err := os.MkdirTemp(root, "ytdlp-*")
	if err != nil {
		return nil, err
	}
	outName := filepath.Base(filename)
	outPath := filepath.Join(tmpDir, outName)
	args := []string{"--no-playlist", "--no-warnings", "--no-mtime", "--no-cache-dir", "--no-part", "--force-overwrites", "-o", outPath}
	for key, value := range buildHeaders(req) {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(value) == "" {
			continue
		}
		args = append(args, "--add-header", key+": "+value)
	}
	args = append(args, "--", req.URL)
	cmd := exec.CommandContext(ctx, s.ytdlpPath, args...)
	cmd.Env = downloadMinimalEnv()
	if output, err := cmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, fmt.Errorf("yt-dlp failed: %s", strings.TrimSpace(string(output)))
	}
	path, info, err := resolveDownloadedFile(tmpDir, outPath)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	if s.maxBytes > 0 && info.Size() > s.maxBytes {
		_ = os.RemoveAll(tmpDir)
		return nil, extract.WrapCode(extract.KindDownloadFailed, "download_too_large", "download exceeds configured size limit", false, nil)
	}
	return &DownloadResult{FilePath: path, Filename: filename, ContentType: detectContentType(path, filename), ContentBytes: info.Size(), Method: "ytdlp"}, nil
}

func buildHeaders(req DownloadRequest) map[string]string {
	headers := map[string]string{}
	if ua := strings.TrimSpace(req.UserAgent); ua != "" {
		headers["User-Agent"] = ua
	}
	if cookie := strings.TrimSpace(req.CookieHeader); cookie != "" {
		headers["Cookie"] = cookie
	}
	if referer := strings.TrimSpace(req.Referer); referer != "" {
		headers["Referer"] = referer
	}
	if origin := strings.TrimSpace(req.Origin); origin != "" {
		headers["Origin"] = origin
	}
	return headers
}

func sanitizeFilename(value string, rawURL string) string {
	return extract.SanitizeFilename(value, filepath.Base(strings.TrimSpace(rawURL)))
}

func ensureDownloadRoot(root string) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return runtimepaths.EnsureSubdir("downloads")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	return root, nil
}

func contentTypeFromName(name string) string {
	if value := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); value != "" {
		return value
	}
	return "application/octet-stream"
}

func cleanupResult(result *DownloadResult) error {
	if result == nil || result.FilePath == "" {
		return nil
	}
	return os.RemoveAll(filepath.Dir(result.FilePath))
}

func (s *Downloader) shouldFallbackToYTDLP(targetURL string, err error) bool {
	if s == nil || s.ytdlpPath == "" {
		return false
	}
	appErr := extract.AsAppError(err)
	if appErr == nil {
		return false
	}
	if appErr.Code != "download_save_failed" && appErr.Code != "download_request_failed" {
		return false
	}
	urlLower := strings.ToLower(strings.TrimSpace(targetURL))
	return strings.Contains(urlLower, "googlevideo.com") || strings.Contains(urlLower, "youtube.com") || strings.Contains(urlLower, "youtu.be")
}

func (s *Downloader) shouldPreferYTDLP(targetURL string) bool {
	if s == nil || s.ytdlpPath == "" {
		return false
	}
	urlLower := strings.ToLower(strings.TrimSpace(targetURL))
	return strings.Contains(urlLower, "googlevideo.com") || strings.Contains(urlLower, "youtube.com") || strings.Contains(urlLower, "youtu.be")
}

func resolveDownloadedFile(dir string, expected string) (string, os.FileInfo, error) {
	if info, err := os.Stat(expected); err == nil {
		return expected, info, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			continue
		}
		return path, info, nil
	}
	return "", nil, fmt.Errorf("yt-dlp output missing")
}

func detectContentType(path string, fallbackName string) string {
	if value := contentTypeFromName(path); value != "application/octet-stream" {
		return value
	}
	if value := contentTypeFromName(fallbackName); value != "application/octet-stream" {
		return value
	}
	file, err := os.Open(path)
	if err != nil {
		return "application/octet-stream"
	}
	defer file.Close()
	buf := make([]byte, 512)
	n, _ := file.Read(buf)
	if n <= 0 {
		return "application/octet-stream"
	}
	return http.DetectContentType(buf[:n])
}

func downloadMinimalEnv() []string {
	keys := []string{"PATH", "SYSTEMROOT", "WINDIR", "HOME", "TMP", "TEMP"}
	env := make([]string, 0, len(keys))
	for _, key := range keys {
		if value, ok := os.LookupEnv(key); ok && value != "" {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func newDownloadLogger(loggers ...*slog.Logger) *slog.Logger {
	if len(loggers) > 0 && loggers[0] != nil {
		return loggers[0]
	}
	return slog.New(slog.NewJSONHandler(downloadDiscardWriter{}, nil))
}

func (s *Downloader) log(ctx context.Context, level slog.Level, message string, attrs ...slog.Attr) {
	if s == nil || s.logger == nil {
		return
	}
	attrs = append([]slog.Attr{slog.String("request_id", middleware.FromContext(ctx))}, attrs...)
	s.logger.LogAttrs(ctx, level, message, attrs...)
}

type downloadDiscardWriter struct{}

func (downloadDiscardWriter) Write(p []byte) (int, error) { return len(p), nil }
