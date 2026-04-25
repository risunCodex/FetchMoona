package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"fetchmoona/internal/api/middleware"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/netutil"
	"fetchmoona/internal/platform/ytdlp"
	"fetchmoona/internal/procenv"
	"fetchmoona/internal/runtimepaths"
	"fetchmoona/internal/storage"
)

type ConvertRequest struct {
	URL          string
	Filename     string
	Format       string
	AudioOnly    bool
	UserAgent    string
	CookieHeader string
}

type ConvertResult struct {
	FilePath     string
	Filename     string
	ContentType  string
	ContentBytes int64
}

type Converter struct {
	ffmpegPath  string
	ffprobePath string
	logger      *slog.Logger
}

type MergeRequest struct {
	URL          string
	Quality      string
	VideoURL     string
	AudioURL     string
	Filename     string
	Format       string
	UserAgent    string
	CookieHeader string
}

type MergeResult struct {
	FilePath           string
	Filename           string
	ContentType        string
	ContentBytes       int64
	SelectionMode      string
	DownloadMethod     string
	SelectedFormatIDs  []string
	SelectedSourceURLs []string
}

type downloadedArtifact struct {
	Path   string
	Method string
}

type Merger struct {
	ffmpegPath     string
	ffprobePath    string
	downloader     *Downloader
	ytdlpPath      string
	metadata       extract.UniversalExtractor
	extractor      SourceExtractor
	logger         *slog.Logger
	maxOutputBytes int64
	maxDuration    time.Duration
	workspaceRoot  string
	workspaceTTL   time.Duration
}

type SourceExtractor interface {
	Extract(ctx context.Context, rawURL string, opts extract.ExtractOptions) (*extract.Result, error)
}

type convertProbeResult struct {
	Streams []struct {
		CodecType string `json:"codec_type"`
	} `json:"streams"`
}

type ffprobeResult struct {
	Streams []struct {
		CodecType string `json:"codec_type"`
		Width     int    `json:"width,omitempty"`
		Height    int    `json:"height,omitempty"`
	} `json:"streams"`
}

func fallbackLogger(loggers ...*slog.Logger) *slog.Logger {
	if len(loggers) > 0 && loggers[0] != nil {
		return loggers[0]
	}
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

func NewConverter(loggers ...*slog.Logger) *Converter {
	path := resolveBinary("ffmpeg", "ffmpeg.exe")
	probePath := resolveBinary("ffprobe", "ffprobe.exe")
	return &Converter{ffmpegPath: path, ffprobePath: probePath, logger: fallbackLogger(loggers...)}
}

func (s *Converter) Convert(ctx context.Context, req ConvertRequest) (*ConvertResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(req.URL) == "" {
		return nil, extract.WrapCode(extract.KindInvalidInput, "convert_url_required", "url is required", false, nil)
	}
	if s.ffmpegPath == "" {
		return nil, extract.WrapCode(extract.KindInternal, "ffmpeg_unavailable", "ffmpeg is unavailable", false, nil)
	}
	s.logInfo(ctx, "convert_stage", slog.String("stage", "start"), slog.String("url", req.URL), slog.String("format", strings.TrimSpace(req.Format)))
	format := normalizeConvertFormat(req.Format, req.AudioOnly)
	filename := sanitizeConvertOutputName(req.Filename, format)
	convertRoot, err := runtimepaths.EnsureSubdir("conversions")
	if err != nil {
		return nil, extract.WrapCode(extract.KindInternal, "convert_output_create_failed", "failed to create output file", false, err)
	}
	file, err := os.CreateTemp(convertRoot, "convert-*")
	if err != nil {
		return nil, extract.WrapCode(extract.KindInternal, "convert_output_create_failed", "failed to create output file", false, err)
	}
	outputPath := file.Name() + "." + format
	_ = file.Close()
	_ = os.Remove(file.Name())
	args := buildConvertFFmpegArgs(req, format, outputPath)
	cmd := exec.CommandContext(ctx, s.ffmpegPath, args...)
	cmd.Env = procenv.MinimalEnv()
	if output, err := cmd.CombinedOutput(); err != nil {
		_ = os.Remove(outputPath)
		s.logWarn(ctx, "convert_stage", slog.String("stage", "command_failed"), slog.String("url", req.URL), slog.String("error", strings.TrimSpace(string(output))))
		return nil, extract.WrapCode(extract.KindConvertFailed, "convert_command_failed", strings.TrimSpace(string(output)), false, err)
	}
	info, err := os.Stat(outputPath)
	if err != nil {
		return nil, extract.WrapCode(extract.KindInternal, "convert_output_missing", "converted output not found", false, err)
	}
	if err := s.verifyConvertedOutput(ctx, outputPath, req.AudioOnly || isAudioFormat(format)); err != nil {
		_ = os.Remove(outputPath)
		return nil, err
	}
	s.logInfo(ctx, "convert_stage", slog.String("stage", "completed"), slog.String("url", req.URL), slog.String("format", format), slog.Int64("bytes", info.Size()))
	return &ConvertResult{FilePath: outputPath, Filename: filename, ContentType: convertContentTypeFromFormat(format), ContentBytes: info.Size()}, nil
}

func (s *Converter) verifyConvertedOutput(ctx context.Context, path string, audioOnly bool) error {
	if s == nil || s.ffprobePath == "" || strings.TrimSpace(path) == "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, s.ffprobePath, "-v", "error", "-show_entries", "stream=codec_type", "-of", "json", path)
	cmd.Env = procenv.MinimalEnv()
	output, err := cmd.CombinedOutput()
	if err != nil {
		return extract.WrapCode(extract.KindConvertFailed, "convert_validation_failed", strings.TrimSpace(string(output)), false, err)
	}
	var probe convertProbeResult
	if err := json.Unmarshal(output, &probe); err != nil {
		return extract.WrapCode(extract.KindConvertFailed, "convert_validation_failed", "invalid ffprobe output", false, err)
	}
	return validateConvertProbeStreams(probe, audioOnly)
}

func validateConvertProbeStreams(probe convertProbeResult, audioOnly bool) error {
	hasAudio := false
	hasVideo := false
	for _, stream := range probe.Streams {
		switch strings.TrimSpace(stream.CodecType) {
		case "audio":
			hasAudio = true
		case "video":
			hasVideo = true
		}
	}
	if audioOnly {
		if !hasAudio {
			return extract.WrapCode(extract.KindConvertFailed, "convert_validation_missing_audio", "converted output is missing audio", false, nil)
		}
		return nil
	}
	if !hasVideo {
		return extract.WrapCode(extract.KindConvertFailed, "convert_validation_missing_video", "converted output is missing video", false, nil)
	}
	return nil
}

func isAudioFormat(format string) bool {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "mp3", "m4a", "aac", "opus", "ogg", "wav", "flac":
		return true
	default:
		return false
	}
}

func buildConvertFFmpegArgs(req ConvertRequest, format, outputPath string) []string {
	args := []string{"-hide_banner", "-loglevel", "error"}
	if ua := strings.TrimSpace(req.UserAgent); ua != "" {
		args = append(args, "-user_agent", ua)
	}
	if cookie := strings.TrimSpace(req.CookieHeader); cookie != "" {
		args = append(args, "-headers", fmt.Sprintf("Cookie: %s\r\n", cookie))
	}
	args = append(args, "-i", req.URL)
	if req.AudioOnly || format == "mp3" || format == "m4a" || format == "aac" || format == "opus" {
		args = append(args, "-vn")
		switch format {
		case "m4a", "aac":
			args = append(args, "-c:a", "aac", "-b:a", "192k")
		case "opus":
			args = append(args, "-c:a", "libopus", "-b:a", "128k")
		default:
			args = append(args, "-c:a", "libmp3lame", "-q:a", "0")
		}
	} else {
		switch format {
		case "webm":
			args = append(args, "-c:v", "libvpx-vp9", "-c:a", "libopus")
		case "mkv":
			args = append(args, "-c", "copy")
		default:
			args = append(args, "-c:v", "copy", "-c:a", "aac", "-movflags", "+faststart")
		}
	}
	args = append(args, "-f", ffmpegMuxerForFormat(format), outputPath)
	return args
}

func normalizeConvertFormat(value string, audioOnly bool) string {
	format := strings.ToLower(strings.TrimSpace(value))
	if format == "" {
		if audioOnly {
			return "mp3"
		}
		return "mp4"
	}
	return format
}

func sanitizeConvertOutputName(name string, format string) string {
	base := extract.SanitizeFilename(name, "converted")
	return extract.EnsureFilenameExtension(base, format)
}

func convertContentTypeFromFormat(format string) string {
	if value := mime.TypeByExtension("." + format); value != "" {
		return value
	}
	switch format {
	case "mp3":
		return "audio/mpeg"
	case "m4a", "aac":
		return "audio/mp4"
	case "opus":
		return "audio/ogg"
	case "webm":
		return "video/webm"
	case "mkv":
		return "video/x-matroska"
	default:
		return "video/mp4"
	}
}

func ffmpegMuxerForFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "m4a":
		return "ipod"
	case "aac":
		return "adts"
	default:
		return strings.ToLower(strings.TrimSpace(format))
	}
}

func NewMerger(dl *Downloader, ytdlpBinary string, sourceExtractor SourceExtractor, maxOutputBytes int64, maxDuration time.Duration, loggers ...*slog.Logger) *Merger {
	ffmpegPath := resolveBinary("ffmpeg", "ffmpeg.exe")
	ffprobePath := resolveBinary("ffprobe", "ffprobe.exe")
	ytdlpPath := strings.TrimSpace(ytdlpBinary)
	if ytdlpPath == "" {
		ytdlpPath = resolveBinary("yt-dlp", "yt-dlp.exe")
	} else {
		resolved, _ := exec.LookPath(ytdlpPath)
		if resolved != "" {
			ytdlpPath = resolved
		}
	}
	var metadata extract.UniversalExtractor
	if ytdlpPath != "" {
		metadata = ytdlp.NewExtractor(ytdlpPath, nil)
	}
	workspaceRoot := runtimepaths.Subdir("workspaces")
	_ = os.MkdirAll(workspaceRoot, 0o755)
	return &Merger{
		ffmpegPath:     ffmpegPath,
		ffprobePath:    ffprobePath,
		downloader:     dl,
		ytdlpPath:      ytdlpPath,
		metadata:       metadata,
		extractor:      sourceExtractor,
		logger:         fallbackLogger(loggers...),
		maxOutputBytes: maxOutputBytes,
		maxDuration:    maxDuration,
		workspaceRoot:  workspaceRoot,
		workspaceTTL:   30 * time.Minute,
	}
}

func (s *Merger) Merge(ctx context.Context, req MergeRequest, update func(storage.JobUpdate)) (*MergeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(req.URL) != "" {
		s.logInfo(ctx, "merge_stage", slog.String("stage", "source_request"), slog.String("url", req.URL), slog.String("quality", req.Quality), slog.String("format", req.Format))
		return s.mergeFromSource(ctx, req, update)
	}
	if strings.TrimSpace(req.VideoURL) == "" || strings.TrimSpace(req.AudioURL) == "" {
		return nil, extract.WrapCode(extract.KindInvalidInput, "merge_pair_required", "video_url and audio_url are required", false, nil)
	}
	if s.ffmpegPath == "" {
		return nil, extract.WrapCode(extract.KindInternal, "ffmpeg_unavailable", "ffmpeg is unavailable", false, nil)
	}
	if s.downloader == nil {
		return nil, extract.WrapCode(extract.KindInternal, "downloader_unavailable", "downloader is unavailable", false, nil)
	}
	format := normalizeMergeFormat(req.Format)
	filename := sanitizeMergeOutputName(req.Filename, format)
	videoResult, audioResult, err := s.downloader.DownloadPair(ctx,
		DownloadRequest{URL: req.VideoURL, Filename: "video-source", UserAgent: req.UserAgent, CookieHeader: netutil.CookieForSameHost(req.CookieHeader, req.VideoURL, req.AudioURL)},
		DownloadRequest{URL: req.AudioURL, Filename: "audio-source", UserAgent: req.UserAgent, CookieHeader: netutil.CookieForSameHost(req.CookieHeader, req.AudioURL, req.VideoURL)},
	)
	if err != nil {
		return nil, err
	}
	if update != nil {
		update(storage.JobUpdate{State: storage.StateMerging})
	}
	defer downloaderCleanup(videoResult)
	defer downloaderCleanup(audioResult)
	outputPath, info, err := s.mergeLocalFiles(ctx, videoResult.FilePath, audioResult.FilePath, format)
	if err != nil {
		return nil, err
	}
	return &MergeResult{FilePath: outputPath, Filename: filename, ContentType: mergeContentTypeFromFormat(format), ContentBytes: info.Size(), SelectionMode: "explicit_pair", SelectedSourceURLs: []string{req.VideoURL, req.AudioURL}}, nil
}

func (s *Merger) mergeFromSource(ctx context.Context, req MergeRequest, update func(storage.JobUpdate)) (*MergeResult, error) {
	if s.extractor == nil && (s.ytdlpPath == "" || s.metadata == nil) {
		return nil, extract.WrapCode(extract.KindInternal, "ytdlp_unavailable", "yt-dlp is unavailable", false, nil)
	}
	format := normalizeMergeFormat(req.Format)
	filename := sanitizeMergeOutputName(req.Filename, format)
	result, err := s.extractFromSource(ctx, req.URL, req.CookieHeader)
	if err != nil {
		return nil, err
	}
	result, err = extract.FinalizeResult(result, req.URL, result.Platform, result.ExtractProfile)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Filename) == "" {
		filename = mergeFilenameFromExtract(result, format)
	}
	if err := s.validateDuration(result); err != nil {
		return nil, err
	}
	selection, err := Select(result, req.Quality, format)
	if err != nil {
		return nil, err
	}
	tmpDir, err := s.workspaceDir(req, selection)
	if err != nil {
		return nil, extract.WrapCode(extract.KindInternal, "merge_workspace_create_failed", "failed to create temp dir", false, err)
	}
	if selection.Mode == "progressive" {
		if err := s.preflightCandidate(ctx, selection.Video, req); err != nil {
			if strings.TrimSpace(selection.Video.FormatID) != "" {
				selection.Video.IsProgressive = false
				selection.Mode = "fallback"
			} else {
				return nil, err
			}
		}
	}
	if selection.Mode == "progressive" {
		artifact, err := s.downloadCandidate(ctx, req.URL, filepath.Join(tmpDir, "progressive"), selection.Video, req, update)
		if err != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, err
		}
		if err := s.verifyMediaArtifact(ctx, artifact.Path, true, true); err != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, err
		}
		if err := s.validateRequestedQuality(ctx, artifact.Path, req.Quality); err != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, err
		}
		info, err := os.Stat(artifact.Path)
		if err != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, extract.WrapCode(extract.KindInternal, "artifact_missing", "downloaded artifact not found", false, err)
		}
		if err := s.ensureOutputSize(info.Size()); err != nil {
			_ = os.RemoveAll(tmpDir)
			return nil, err
		}
		return &MergeResult{FilePath: artifact.Path, Filename: filename, ContentType: mergeContentTypeFromFormat(format), ContentBytes: info.Size(), SelectionMode: selection.Mode, DownloadMethod: artifact.Method, SelectedFormatIDs: selection.SelectedIDs, SelectedSourceURLs: collectSelectionURLs(selection)}, nil
	}
	if s.ffmpegPath == "" {
		_ = os.RemoveAll(tmpDir)
		return nil, extract.WrapCode(extract.KindInternal, "ffmpeg_unavailable", "ffmpeg is unavailable", false, nil)
	}
	videoArtifact, audioArtifact, err := s.downloadSelectionPair(ctx, req, tmpDir, selection, update)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	outputPath := filepath.Join(tmpDir, filename)
	if _, err := s.runFFmpegMerge(ctx, videoArtifact.Path, audioArtifact.Path, format, outputPath); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	if err := s.verifyMediaArtifact(ctx, outputPath, true, true); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	if err := s.validateRequestedQuality(ctx, outputPath, req.Quality); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	info, err := os.Stat(outputPath)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, extract.WrapCode(extract.KindInternal, "merge_output_missing", "merged output not found", false, err)
	}
	if err := s.ensureOutputSize(info.Size()); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	return &MergeResult{FilePath: outputPath, Filename: filename, ContentType: mergeContentTypeFromFormat(format), ContentBytes: info.Size(), SelectionMode: selection.Mode, DownloadMethod: joinDownloadMethods(videoArtifact.Method, audioArtifact.Method), SelectedFormatIDs: selection.SelectedIDs, SelectedSourceURLs: collectSelectionURLs(selection)}, nil
}

func (s *Merger) mergeLocalFiles(ctx context.Context, videoPath, audioPath, format string) (string, os.FileInfo, error) {
	mergeRoot, err := runtimepaths.EnsureSubdir("merges")
	if err != nil {
		return "", nil, extract.WrapCode(extract.KindInternal, "merge_output_create_failed", "failed to create output file", false, err)
	}
	file, err := os.CreateTemp(mergeRoot, "merge-*")
	if err != nil {
		return "", nil, extract.WrapCode(extract.KindInternal, "merge_output_create_failed", "failed to create output file", false, err)
	}
	outputPath := file.Name() + "." + format
	_ = file.Close()
	_ = os.Remove(file.Name())
	if _, err := s.runFFmpegMerge(ctx, videoPath, audioPath, format, outputPath); err != nil {
		return "", nil, err
	}
	if err := s.verifyMediaArtifact(ctx, outputPath, true, true); err != nil {
		_ = os.Remove(outputPath)
		return "", nil, err
	}
	info, err := os.Stat(outputPath)
	if err != nil {
		return "", nil, extract.WrapCode(extract.KindInternal, "merge_output_missing", "merged output not found", false, err)
	}
	if err := s.ensureOutputSize(info.Size()); err != nil {
		_ = os.Remove(outputPath)
		return "", nil, err
	}
	return outputPath, info, nil
}

func (s *Merger) runFFmpegMerge(ctx context.Context, videoPath, audioPath, format, outputPath string) ([]byte, error) {
	var output []byte
	for attempt := 0; attempt < 2; attempt++ {
		_ = os.Remove(outputPath)
		cmd := exec.CommandContext(ctx, s.ffmpegPath, buildFFmpegArgs(videoPath, audioPath, format, outputPath)...)
		cmd.Env = procenv.MinimalEnv()
		output, _ = cmd.CombinedOutput()
		if cmd.ProcessState != nil && cmd.ProcessState.Success() {
			return output, nil
		}
		if attempt == 0 && s != nil && s.logger != nil {
			s.logger.Warn("ffmpeg first attempt failed, retrying", "output", strings.TrimSpace(string(output)))
		}
	}
	trimmed := strings.TrimSpace(string(output))
	if trimmed == "" {
		trimmed = "ffmpeg merge failed"
	}
	return nil, extract.WrapCode(extract.KindMergeFailed, "merge_command_failed", trimmed, false, nil)
}

func (s *Merger) downloadCandidate(ctx context.Context, pageURL, outputBase string, candidate *Candidate, req MergeRequest, update func(storage.JobUpdate)) (*downloadedArtifact, error) {
	if candidate == nil {
		return nil, extract.WrapCode(extract.KindExtractionFailed, "selector_candidate_missing", "selected source is missing", false, nil)
	}
	if s.canReuseWorkspace(req) {
		if existing := existingOutputPath(outputBase); existing != "" {
			return &downloadedArtifact{Path: existing, Method: "reuse_existing"}, nil
		}
	}
	if s.shouldUseDirectCandidate(candidate) {
		if err := s.preflightCandidate(ctx, candidate, req); err != nil {
			if strings.TrimSpace(candidate.FormatID) != "" {
				return s.downloadWithYTDLP(ctx, pageURL, candidate.FormatID, outputBase, req, candidate, update)
			}
			return nil, err
		}
		if s.downloader == nil {
			return nil, extract.WrapCode(extract.KindInternal, "downloader_unavailable", "downloader is unavailable", false, nil)
		}
		result, err := s.downloader.Download(ctx, DownloadRequest{URL: candidate.URL, Filename: filepath.Base(outputBase), UserAgent: req.UserAgent, CookieHeader: netutil.CookieForSameHost(req.CookieHeader, pageURL, candidate.URL), Referer: candidate.Referer, Origin: candidate.Origin, TempRoot: filepath.Dir(outputBase)}, update)
		if err != nil {
			return nil, err
		}
		return &downloadedArtifact{Path: result.FilePath, Method: result.Method}, nil
	}
	if strings.TrimSpace(candidate.FormatID) != "" {
		return s.downloadWithYTDLP(ctx, pageURL, candidate.FormatID, outputBase, req, candidate, update)
	}
	if s.downloader == nil {
		return nil, extract.WrapCode(extract.KindInternal, "downloader_unavailable", "downloader is unavailable", false, nil)
	}
	result, err := s.downloader.Download(ctx, DownloadRequest{URL: candidate.URL, Filename: filepath.Base(outputBase), UserAgent: req.UserAgent, CookieHeader: netutil.CookieForSameHost(req.CookieHeader, pageURL, candidate.URL), Referer: candidate.Referer, Origin: candidate.Origin, TempRoot: filepath.Dir(outputBase)}, update)
	if err != nil {
		return nil, err
	}
	return &downloadedArtifact{Path: result.FilePath, Method: result.Method}, nil
}

func (s *Merger) preflightCandidate(ctx context.Context, candidate *Candidate, req MergeRequest) error {
	if candidate == nil || s.downloader == nil || !s.shouldUseDirectCandidate(candidate) {
		return nil
	}
	_, err := s.downloader.Preflight(ctx, DownloadRequest{URL: candidate.URL, Filename: "preflight", UserAgent: req.UserAgent, CookieHeader: netutil.CookieForSameHost(req.CookieHeader, req.URL, candidate.URL), Referer: candidate.Referer, Origin: candidate.Origin})
	return err
}

func (s *Merger) extractFromSource(ctx context.Context, rawURL, cookie string) (*extract.Result, error) {
	if s.extractor != nil {
		return s.extractor.Extract(ctx, rawURL, extract.ExtractOptions{CookieHeader: cookie, UseAuth: strings.TrimSpace(cookie) != ""})
	}
	return s.metadata.Extract(ctx, rawURL, extract.ExtractOptions{CookieHeader: cookie, UseAuth: strings.TrimSpace(cookie) != ""})
}

func (s *Merger) downloadWithYTDLP(ctx context.Context, rawURL string, selectorValue string, outputBase string, req MergeRequest, candidate *Candidate, update func(storage.JobUpdate)) (*downloadedArtifact, error) {
	outputTemplate := outputBase + ".%(ext)s"
	args := s.buildYTDLPDownloadArgs(rawURL, selectorValue, outputTemplate, req, candidate)

	// Add progress flags
	args = append([]string{"--newline", "--progress", "--progress-template", "download:[download] %(progress._percent_str)s of %(progress._total_bytes_str)s at %(progress._speed_str)s ETA %(progress._eta_str)s"}, args...)

	cmd := exec.CommandContext(ctx, s.ytdlpPath, args...)
	cmd.Env = procenv.MinimalEnv()

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	if update != nil {
		scanYTDLPProgress(stdout, update)
	} else {
		_, _ = io.Copy(io.Discard, stdout)
	}

	if err := cmd.Wait(); err != nil {
		trimmed := "yt-dlp download failed"
		return nil, extract.WrapCode(extract.KindDownloadFailed, "download_command_failed", trimmed, true, err)
	}

	matches, err := filepath.Glob(outputBase + ".*")
	if err != nil || len(matches) == 0 {
		return nil, extract.WrapCode(extract.KindInternal, "download_output_missing", "downloaded output not found", false, err)
	}
	return &downloadedArtifact{Path: matches[0], Method: "ytdlp"}, nil
}

func (s *Merger) buildYTDLPDownloadArgs(rawURL string, selectorValue string, outputTemplate string, req MergeRequest, candidate *Candidate) []string {
	args := []string{"--ignore-config", "--no-config-locations", "--continue", "--retries", "5", "--fragment-retries", "5", "--downloader", "native", "--concurrent-fragments", "16", "--http-chunk-size", "10M"}
	if ua := sanitizeHeaderValue(req.UserAgent); ua != "" {
		args = append(args, "--user-agent", ua)
	}
	if cookie := sanitizeHeaderValue(req.CookieHeader); cookie != "" {
		args = append(args, "--add-header", "Cookie: "+cookie)
	}
	if candidate != nil {
		if referer := sanitizeHeaderValue(candidate.Referer); referer != "" {
			args = append(args, "--add-header", "Referer: "+referer)
		}
		if origin := sanitizeHeaderValue(candidate.Origin); origin != "" {
			args = append(args, "--add-header", "Origin: "+origin)
		}
	}
	args = append(args, "-f", selectorValue, "-o", outputTemplate, "--", rawURL)
	return args
}

func (s *Merger) downloadSelectionPair(ctx context.Context, req MergeRequest, tmpDir string, selection *Selection, update func(storage.JobUpdate)) (*downloadedArtifact, *downloadedArtifact, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type pairResult struct {
		kind     string
		artifact *downloadedArtifact
		err      error
	}
	results := make(chan pairResult, 2)
	run := func(kind string, outputBase string, candidate *Candidate) {
		go func() {
			artifact, err := s.downloadCandidate(ctx, req.URL, outputBase, candidate, req, update)
			results <- pairResult{kind: kind, artifact: artifact, err: err}
		}()
	}
	run("video", filepath.Join(tmpDir, "video"), selection.Video)
	run("audio", filepath.Join(tmpDir, "audio"), selection.Audio)
	var videoArtifact, audioArtifact *downloadedArtifact
	for i := 0; i < 2; i++ {
		result := <-results
		if result.err != nil {
			cancel()
			if videoArtifact != nil {
				cleanupDownloadedPath(videoArtifact.Path)
			}
			if audioArtifact != nil {
				cleanupDownloadedPath(audioArtifact.Path)
			}
			return nil, nil, result.err
		}
		if result.kind == "video" {
			videoArtifact = result.artifact
		} else {
			audioArtifact = result.artifact
		}
	}
	if videoArtifact == nil || audioArtifact == nil || strings.TrimSpace(videoArtifact.Path) == "" || strings.TrimSpace(audioArtifact.Path) == "" {
		if videoArtifact != nil {
			cleanupDownloadedPath(videoArtifact.Path)
		}
		if audioArtifact != nil {
			cleanupDownloadedPath(audioArtifact.Path)
		}
		return nil, nil, extract.WrapCode(extract.KindDownloadFailed, "download_pair_incomplete", "failed to download media pair", true, nil)
	}
	return videoArtifact, audioArtifact, nil
}

func joinDownloadMethods(values ...string) string {
	parts := make([]string, 0, len(values))
	seen := map[string]struct{}{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		parts = append(parts, value)
	}
	return strings.Join(parts, "+")
}

func (s *Merger) shouldUseDirectCandidate(candidate *Candidate) bool {
	if candidate == nil || strings.TrimSpace(candidate.URL) == "" {
		return false
	}
	if strings.TrimSpace(candidate.FormatID) != "" && prefersYTDLPCandidateURL(candidate.URL) {
		return false
	}
	protocol := strings.ToLower(strings.TrimSpace(candidate.Protocol))
	return protocol == "" || protocol == "https" || protocol == "http"
}

func prefersYTDLPCandidateURL(rawURL string) bool {
	value := strings.ToLower(strings.TrimSpace(rawURL))
	return strings.Contains(value, "googlevideo.com") || strings.Contains(value, "youtube.com") || strings.Contains(value, "youtu.be")
}

func cleanupDownloadedPath(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	_ = os.Remove(path)
	_ = os.RemoveAll(filepath.Dir(path))
}

func (s *Merger) verifyMediaArtifact(ctx context.Context, path string, expectVideo bool, expectAudio bool) error {
	if strings.TrimSpace(path) == "" || s.ffprobePath == "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, s.ffprobePath, "-v", "error", "-show_entries", "stream=codec_type", "-of", "json", path)
	cmd.Env = procenv.MinimalEnv()
	output, err := cmd.CombinedOutput()
	if err != nil {
		trimmed := strings.TrimSpace(string(output))
		if trimmed == "" {
			trimmed = "ffprobe validation failed"
		}
		return extract.WrapCode(extract.KindMergeFailed, "merge_validation_failed", trimmed, false, err)
	}
	var probe ffprobeResult
	if err := json.Unmarshal(output, &probe); err != nil {
		return extract.WrapCode(extract.KindMergeFailed, "merge_validation_invalid_output", "ffprobe returned invalid output", false, err)
	}
	return validateProbeStreams(probe, expectVideo, expectAudio)
}

func validateProbeStreams(probe ffprobeResult, expectVideo bool, expectAudio bool) error {
	var hasVideo, hasAudio bool
	for _, stream := range probe.Streams {
		switch strings.TrimSpace(stream.CodecType) {
		case "video":
			hasVideo = true
		case "audio":
			hasAudio = true
		}
	}
	if expectVideo && !hasVideo {
		return extract.WrapCode(extract.KindMergeFailed, "merge_validation_missing_video", "merged artifact is missing a video stream", false, nil)
	}
	if expectAudio && !hasAudio {
		return extract.WrapCode(extract.KindMergeFailed, "merge_validation_missing_audio", "merged artifact is missing an audio stream", false, nil)
	}
	return nil
}

func (s *Merger) validateRequestedQuality(ctx context.Context, path string, requestedQuality string) error {
	targetHeight := parseTargetHeight(requestedQuality)
	if targetHeight <= 0 || strings.TrimSpace(path) == "" || s.ffprobePath == "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, s.ffprobePath, "-v", "error", "-show_entries", "stream=codec_type,width,height", "-of", "json", path)
	cmd.Env = procenv.MinimalEnv()
	output, err := cmd.CombinedOutput()
	if err != nil {
		return nil
	}
	var probe ffprobeResult
	if err := json.Unmarshal(output, &probe); err != nil {
		return nil
	}
	actualHeight := 0
	for _, stream := range probe.Streams {
		if strings.TrimSpace(stream.CodecType) == "video" && stream.Height > actualHeight {
			actualHeight = stream.Height
		}
	}
	if actualHeight > 0 && actualHeight+16 < targetHeight {
		return extract.WrapCode(extract.KindMergeFailed, "merge_quality_mismatch", fmt.Sprintf("requested quality %q but output height was %dp", strings.TrimSpace(requestedQuality), actualHeight), false, nil)
	}
	return nil
}

func buildFFmpegArgs(videoPath, audioPath, format, outputPath string) []string {
	args := []string{"-hide_banner", "-loglevel", "error"}
	args = append(args, "-i", videoPath, "-i", audioPath, "-c:v", "copy", "-c:a", "copy", "-map", "0:v:0", "-map", "1:a:0")
	if format == "mp4" {
		args = append(args, "-movflags", "+faststart")
	}
	args = append(args, "-f", format, outputPath)
	return args
}

func normalizeMergeFormat(value string) string {
	format := strings.ToLower(strings.TrimSpace(value))
	if format == "" {
		return "mp4"
	}
	return format
}

func sanitizeMergeOutputName(name string, format string) string {
	base := extract.SanitizeFilename(name, "merged")
	return extract.EnsureFilenameExtension(base, format)
}

func mergeFilenameFromExtract(result *extract.Result, format string) string {
	if result == nil {
		return sanitizeMergeOutputName("", format)
	}
	if strings.TrimSpace(result.Filename) != "" {
		return extract.EnsureFilenameExtension(strings.TrimSpace(result.Filename), format)
	}
	return sanitizeMergeOutputName("", format)
}

func mergeContentTypeFromFormat(format string) string {
	if value := mime.TypeByExtension("." + format); value != "" {
		return value
	}
	if format == "mkv" {
		return "video/x-matroska"
	}
	return "video/mp4"
}

func downloaderCleanup(result *DownloadResult) {
	if result == nil || result.FilePath == "" {
		return
	}
	_ = cleanupResult(result)
}

func collectSelectionURLs(selection *Selection) []string {
	urls := make([]string, 0, 2)
	if selection != nil && selection.Video != nil && strings.TrimSpace(selection.Video.URL) != "" {
		urls = append(urls, selection.Video.URL)
	}
	if selection != nil && selection.Audio != nil && strings.TrimSpace(selection.Audio.URL) != "" {
		urls = append(urls, selection.Audio.URL)
	}
	return urls
}

func resolveBinary(names ...string) string {
	for _, name := range names {
		path, _ := exec.LookPath(name)
		if path != "" {
			return path
		}
	}
	return ""
}

func (s *Merger) workspaceDir(req MergeRequest, selection *Selection) (string, error) {
	root := s.workspaceRoot
	if strings.TrimSpace(root) == "" {
		root = runtimepaths.Subdir("workspaces")
	}
	dir := filepath.Join(root, workspaceKey(req, selection))
	if info, err := os.Stat(dir); err == nil && s.workspaceTTL > 0 && time.Since(info.ModTime()) > s.workspaceTTL {
		_ = os.RemoveAll(dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func workspaceKey(req MergeRequest, selection *Selection) string {
	selected := ""
	if selection != nil {
		selected = strings.Join(selection.SelectedIDs, ",")
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(req.URL) + "\n" + strings.TrimSpace(req.VideoURL) + "\n" + strings.TrimSpace(req.AudioURL) + "\n" + strings.TrimSpace(req.Quality) + "\n" + strings.TrimSpace(req.Format) + "\n" + shortCookieHash(req.CookieHeader) + "\n" + selected))
	return hex.EncodeToString(sum[:8])
}

func existingOutputPath(outputBase string) string {
	matches, err := filepath.Glob(outputBase + ".*")
	if err != nil || len(matches) == 0 {
		return ""
	}
	return matches[0]
}

func (s *Merger) canReuseWorkspace(req MergeRequest) bool {
	if s == nil {
		return false
	}
	return strings.TrimSpace(req.CookieHeader) == ""
}

func shortCookieHash(cookie string) string {
	cookie = strings.TrimSpace(cookie)
	if cookie == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(cookie))
	return hex.EncodeToString(sum[:])[:8]
}

func (s *Merger) ensureOutputSize(size int64) error {
	if s == nil || s.maxOutputBytes <= 0 || size <= s.maxOutputBytes {
		return nil
	}
	return extract.WrapCode(extract.KindMergeFailed, "merge_output_too_large", "merged output exceeds configured size limit", false, nil)
}

func (s *Merger) validateDuration(result *extract.Result) error {
	if s == nil || s.maxDuration <= 0 || result == nil {
		return nil
	}
	limit := s.maxDuration.Seconds()
	for _, item := range result.Media {
		for _, source := range item.Sources {
			if source.DurationSeconds > limit {
				return extract.WrapCode(extract.KindInvalidInput, "media_duration_exceeded", "media duration exceeds configured limit", false, nil)
			}
		}
	}
	return nil
}

func (s *Converter) log(ctx context.Context, level slog.Level, message string, attrs ...slog.Attr) {
	if s == nil || s.logger == nil {
		return
	}
	attrs = append([]slog.Attr{slog.String("request_id", middleware.FromContext(ctx))}, attrs...)
	s.logger.LogAttrs(ctx, level, message, attrs...)
}

func (s *Converter) logInfo(ctx context.Context, msg string, attrs ...slog.Attr) {
	s.log(ctx, slog.LevelInfo, msg, attrs...)
}

func (s *Converter) logWarn(ctx context.Context, msg string, attrs ...slog.Attr) {
	s.log(ctx, slog.LevelWarn, msg, attrs...)
}

func (s *Converter) logError(ctx context.Context, msg string, attrs ...slog.Attr) {
	s.log(ctx, slog.LevelError, msg, attrs...)
}

func (s *Merger) log(ctx context.Context, level slog.Level, message string, attrs ...slog.Attr) {
	if s == nil || s.logger == nil {
		return
	}
	attrs = append([]slog.Attr{slog.String("request_id", middleware.FromContext(ctx))}, attrs...)
	s.logger.LogAttrs(ctx, level, message, attrs...)
}

func (s *Merger) logInfo(ctx context.Context, msg string, attrs ...slog.Attr) {
	s.log(ctx, slog.LevelInfo, msg, attrs...)
}

func (s *Merger) logWarn(ctx context.Context, msg string, attrs ...slog.Attr) {
	s.log(ctx, slog.LevelWarn, msg, attrs...)
}

func (s *Merger) logError(ctx context.Context, msg string, attrs ...slog.Attr) {
	s.log(ctx, slog.LevelError, msg, attrs...)
}
