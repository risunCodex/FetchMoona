package ytdlp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/runtimepaths"
)

type Output struct{ Stdout, Stderr []byte }
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (Output, error)
}
type ExecRunner struct{}
type Extractor struct {
	binaryPath string
	runner     Runner
}
type CommandOptions struct{ CookieFile string }
type Dump struct {
	ID               string   `json:"id"`
	WebpageURL       string   `json:"webpage_url"`
	WebpageURLDomain string   `json:"webpage_url_domain"`
	OriginalURL      string   `json:"original_url"`
	Extractor        string   `json:"extractor"`
	ExtractorKey     string   `json:"extractor_key"`
	Title            string   `json:"title"`
	Description      string   `json:"description"`
	Uploader         string   `json:"uploader"`
	UploaderID       string   `json:"uploader_id"`
	Thumbnail        string   `json:"thumbnail"`
	URL              string   `json:"url"`
	Ext              string   `json:"ext"`
	Duration         float64  `json:"duration"`
	ViewCount        int64    `json:"view_count"`
	LikeCount        int64    `json:"like_count"`
	CommentCount     int64    `json:"comment_count"`
	RepostCount      int64    `json:"repost_count"`
	ShareCount       int64    `json:"share_count"`
	BookmarkCount    int64    `json:"bookmark_count"`
	Formats          []Format `json:"formats"`
	Entries          []Dump   `json:"entries"`
}
type Format struct {
	FormatID       string  `json:"format_id"`
	URL            string  `json:"url"`
	Ext            string  `json:"ext"`
	FormatNote     string  `json:"format_note"`
	Resolution     string  `json:"resolution"`
	VCodec         string  `json:"vcodec"`
	ACodec         string  `json:"acodec"`
	MIMEType       string  `json:"mime_type"`
	Protocol       string  `json:"protocol"`
	Width          int     `json:"width"`
	Height         int     `json:"height"`
	Duration       float64 `json:"duration"`
	FileSize       int64   `json:"filesize"`
	FileSizeApprox int64   `json:"filesize_approx"`
}
type cookiePair struct{ name, value string }

var nonAlphaNum = regexp.MustCompile(`[^a-z0-9]+`)

const (
	maxCommandOutputBytes = 8 << 20
	maxCookieFileBytes    = 16 << 10
)

func NewExtractor(binaryPath string, runner Runner) *Extractor {
	if strings.TrimSpace(binaryPath) == "" {
		binaryPath = "yt-dlp"
	}
	if runner == nil {
		runner = ExecRunner{}
	}
	return &Extractor{binaryPath: binaryPath, runner: runner}
}
func (ExecRunner) Run(ctx context.Context, name string, args ...string) (Output, error) {
	if err := validateBinaryPath(name); err != nil {
		return Output{}, err
	}
	cmd := exec.CommandContext(ctx, name, args...)
	stdout := newLimitedBuffer(maxCommandOutputBytes)
	stderr := newLimitedBuffer(maxCommandOutputBytes)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Env = minimalEnv()
	err := cmd.Run()
	if stdout.overflowed || stderr.overflowed {
		return Output{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}, extract.Wrap(extract.KindExtractionFailed, "yt-dlp output exceeded safe limit", nil)
	}
	return Output{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}, err
}
func (e *Extractor) Extract(ctx context.Context, rawURL string, opts extract.ExtractOptions) (*extract.Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cookieFile, err := writeCookieFile(opts.CookieHeader, rawURL)
	if err != nil {
		return nil, extract.Wrap(extract.KindInternal, "failed to prepare cookie file", err)
	}
	defer removeCookieFile(cookieFile)
	output, err := e.runner.Run(ctx, e.binaryPath, buildArgs(rawURL, CommandOptions{CookieFile: cookieFile})...)
	if err != nil {
		stderr := strings.TrimSpace(string(output.Stderr))
		if appErr := classifyCommandError(ctx, stderr, err); appErr != nil {
			return nil, appErr
		}
		if isUnsupportedError(stderr, err) {
			return nil, extract.Wrap(extract.KindUnsupportedPlatform, "platform is not supported", err)
		}
		if stderr == "" {
			stderr = "yt-dlp command failed"
		}
		return nil, extract.Wrap(extract.KindExtractionFailed, stderr, err)
	}
	dump, err := DecodeDump(output.Stdout)
	if err != nil {
		return nil, extract.Wrap(extract.KindExtractionFailed, "invalid yt-dlp output", err)
	}
	return MapResult(rawURL, dump)
}
func buildArgs(rawURL string, opts CommandOptions) []string {
	args := []string{"--ignore-config", "--no-config-locations", "--dump-single-json", "--no-warnings", "--no-playlist", "--skip-download", "--restrict-filenames", "--socket-timeout", "20", "--extractor-retries", "2", "--retry-sleep", "extractor:1", "--", rawURL}
	if opts.CookieFile != "" {
		args = append(args[:len(args)-2], "--cookies", opts.CookieFile, "--", rawURL)
	}
	return args
}

func classifyCommandError(ctx context.Context, stderr string, err error) *extract.AppError {
	lower := strings.ToLower(strings.TrimSpace(stderr))
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) || strings.Contains(lower, "timed out") || strings.Contains(lower, "timeout") {
		return extract.WrapCode(extract.KindTimeout, "ytdlp_timeout", safeCommandMessage(stderr, "yt-dlp timed out"), true, err)
	}
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return extract.WrapCode(extract.KindTimeout, "ytdlp_cancelled", safeCommandMessage(stderr, "yt-dlp was cancelled"), true, err)
	}
	if isAuthError(lower) {
		return extract.WrapCode(extract.KindAuthRequired, "ytdlp_auth_required", safeCommandMessage(stderr, "authentication is required"), false, err)
	}
	if isUpstreamError(lower) {
		return extract.WrapCode(extract.KindUpstreamFailure, "ytdlp_upstream_failure", safeCommandMessage(stderr, "upstream request failed"), true, err)
	}
	return nil
}

func isAuthError(stderr string) bool {
	patterns := []string{
		"sign in to confirm",
		"sign in to confirm your age",
		"login required",
		"authentication required",
		"this video is private",
		"members only",
		"private video",
	}
	for _, pattern := range patterns {
		if strings.Contains(stderr, pattern) {
			return true
		}
	}
	return false
}

func isUpstreamError(stderr string) bool {
	patterns := []string{
		"unable to download webpage",
		"unable to download api page",
		"failed to download",
		"failed to establish a new connection",
		"connection refused",
		"connection reset",
		"remote end closed connection",
		"temporarily unavailable",
		"temporary failure",
		"name or service not known",
		"no such host",
		"429: too many requests",
		"http error 429",
		"http error 500",
		"http error 502",
		"http error 503",
		"http error 504",
	}
	for _, pattern := range patterns {
		if strings.Contains(stderr, pattern) {
			return true
		}
	}
	return false
}

func safeCommandMessage(stderr string, fallback string) string {
	trimmed := strings.TrimSpace(stderr)
	if trimmed == "" {
		return fallback
	}
	return trimmed
}
func writeCookieFile(cookieHeader string, rawURL string) (string, error) {
	if cookieHeader == "" {
		return "", nil
	}
	cookieHeader = sanitizeCookieHeader(cookieHeader)
	if cookieHeader == "" {
		return "", fmt.Errorf("cookie header is empty after sanitization")
	}
	cookieRoot, err := runtimepaths.EnsureSubdir("runtime")
	if err != nil {
		return "", fmt.Errorf("create ytdlp runtime dir: %w", err)
	}
	file, err := os.CreateTemp(cookieRoot, "ytdlp-cookies-*.txt")
	if err != nil {
		return "", fmt.Errorf("create cookie file: %w", err)
	}
	_ = os.Chmod(file.Name(), 0o600)
	domain := cookieDomain(rawURL)
	if domain == "" {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return "", fmt.Errorf("unable to derive cookie domain")
	}
	content := "# Netscape HTTP Cookie File\n"
	for _, part := range splitCookies(cookieHeader) {
		content += fmt.Sprintf("%s\tTRUE\t/\tTRUE\t0\t%s\t%s\n", domain, part.name, part.value)
		if len(content) > maxCookieFileBytes {
			_ = file.Close()
			_ = os.Remove(file.Name())
			return "", fmt.Errorf("cookie file exceeds safe limit")
		}
	}
	if _, err := file.WriteString(content); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return "", fmt.Errorf("write cookie file: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return "", fmt.Errorf("close cookie file: %w", err)
	}
	return file.Name(), nil
}
func removeCookieFile(path string) {
	if path != "" {
		_ = os.Remove(path)
	}
}
func splitCookies(header string) []cookiePair {
	parts := bytes.Split([]byte(header), []byte(";"))
	out := make([]cookiePair, 0, len(parts))
	for _, part := range parts {
		pair := bytes.SplitN(bytes.TrimSpace(part), []byte("="), 2)
		if len(pair) == 2 && len(pair[0]) > 0 {
			name := sanitizeCookieToken(string(bytes.TrimSpace(pair[0])))
			value := sanitizeCookieValue(string(bytes.TrimSpace(pair[1])))
			if name == "" || value == "" {
				continue
			}
			out = append(out, cookiePair{name: name, value: value})
		}
	}
	return out
}
func DecodeDump(data []byte) (*Dump, error) {
	var dump Dump
	if err := json.Unmarshal(data, &dump); err != nil {
		return nil, err
	}
	if strings.TrimSpace(dump.WebpageURL) == "" && strings.TrimSpace(dump.URL) == "" && len(dump.Formats) == 0 && len(dump.Entries) == 0 {
		return nil, fmt.Errorf("yt-dlp output has no media")
	}
	return &dump, nil
}
func MapResult(rawURL string, dump *Dump) (*extract.Result, error) {
	if dump == nil {
		return nil, extract.Wrap(extract.KindExtractionFailed, "yt-dlp output is empty", nil)
	}
	platform := detectPlatform(rawURL, dump)
	media := collectMediaItems(dump)
	media = normalizeDirectProgressiveVideos(media)
	if len(media) == 0 {
		return nil, extract.Wrap(extract.KindExtractionFailed, "yt-dlp output has no variants", nil)
	}
	for i := range media {
		media[i].Index = i
	}
	return &extract.Result{SourceURL: firstNonEmpty(strings.TrimSpace(dump.WebpageURL), rawURL), Platform: platform, ExtractProfile: "generic", ContentType: "post", Visibility: "public", Title: strings.TrimSpace(dump.Title), Author: extract.Author{Name: strings.TrimSpace(dump.Uploader), Handle: strings.TrimSpace(dump.UploaderID)}, Engagement: extract.Engagement{Views: sanitizeStat(dump.ViewCount), Likes: sanitizeStat(dump.LikeCount), Comments: sanitizeStat(dump.CommentCount), Shares: sanitizeStat(maxInt64(dump.RepostCount, dump.ShareCount)), Bookmarks: sanitizeStat(dump.BookmarkCount)}, FileSizeBytes: sumMediaSizes(media), Media: media}, nil
}

func normalizeDirectProgressiveVideos(media []extract.MediaItem) []extract.MediaItem {
	for i := range media {
		if media[i].Type != "video" {
			continue
		}
		for j := range media[i].Sources {
			source := &media[i].Sources[j]
			if !isLikelyDirectProgressiveVideo(*source, media[i].Type) {
				continue
			}
			source.HasVideo = true
			if codec := strings.TrimSpace(source.AudioCodec); codec != "" && !strings.EqualFold(codec, "none") {
				source.HasAudio = true
			} else if shouldAssumeDirectProgressiveAudio(*source) {
				source.HasAudio = true
			}
			source.IsProgressive = source.HasVideo && source.HasAudio
		}
	}
	return media
}

func shouldAssumeDirectProgressiveAudio(source extract.MediaSource) bool {
	value := strings.ToLower(strings.TrimSpace(firstNonEmpty(source.URL, source.Referer, source.Origin)))
	return !strings.Contains(value, "googlevideo.com") && !strings.Contains(value, "youtube.com") && !strings.Contains(value, "youtu.be")
}

func isLikelyDirectProgressiveVideo(source extract.MediaSource, mediaType string) bool {
	if source.IsProgressive || source.HasAudio {
		return false
	}
	if !source.HasVideo && strings.TrimSpace(source.VideoCodec) == "" && strings.TrimSpace(mediaType) != "video" {
		return false
	}
	if strings.ToLower(strings.TrimSpace(source.Container)) != "mp4" {
		return false
	}
	protocol := strings.ToLower(strings.TrimSpace(source.Protocol))
	if protocol != "" && protocol != "https" && protocol != "http" {
		return false
	}
	if strings.TrimSpace(source.URL) == "" {
		return false
	}
	lowerURL := strings.ToLower(strings.TrimSpace(source.URL))
	if strings.Contains(lowerURL, ".m3u8") || strings.Contains(lowerURL, ".mpd") {
		return false
	}
	if strings.TrimSpace(source.Referer) == "" && strings.TrimSpace(source.Origin) == "" {
		return false
	}
	if source.Height <= 0 && qualityFromVariantURL(source.URL) == "" && strings.TrimSpace(source.Quality) == "" {
		return false
	}
	return true
}
func collectMediaItems(dump *Dump) []extract.MediaItem {
	if dump == nil {
		return nil
	}
	if len(dump.Entries) > 0 {
		items := make([]extract.MediaItem, 0, len(dump.Entries))
		for _, entry := range dump.Entries {
			items = append(items, collectMediaItems(&entry)...)
		}
		return dedupeMediaItems(items)
	}
	videoSources, audioSources, imageSources := []extract.MediaSource{}, []extract.MediaSource{}, []extract.MediaSource{}
	for _, format := range dump.Formats {
		variantURL := strings.TrimSpace(format.URL)
		if variantURL == "" || strings.Contains(variantURL, "storyboard") || strings.Contains(variantURL, "/sb/") {
			continue
		}
		hasVideo := hasVideo(format)
		hasAudio := hasAudio(format)
		source := extract.MediaSource{
			FormatID:        strings.TrimSpace(format.FormatID),
			Quality:         variantLabel(format),
			URL:             variantURL,
			Referer:         sourceReferer(dump),
			Origin:          sourceOrigin(dump),
			MIMEType:        variantMIMEType(format),
			Protocol:        strings.TrimSpace(format.Protocol),
			Container:       strings.ToLower(strings.TrimSpace(format.Ext)),
			VideoCodec:      strings.TrimSpace(format.VCodec),
			AudioCodec:      strings.TrimSpace(format.ACodec),
			Width:           inferredWidth(format),
			Height:          inferredHeight(format),
			DurationSeconds: formatDuration(dump, format),
			FileSizeBytes:   formatSize(format),
			HasAudio:        hasAudio,
			HasVideo:        hasVideo,
			IsProgressive:   hasVideo && hasAudio,
		}
		if strings.HasPrefix(source.MIMEType, "image/") {
			imageSources = append(imageSources, source)
			continue
		}
		if isAudioOnly(format) {
			audioSources = append(audioSources, source)
			continue
		}
		if !strings.HasPrefix(source.MIMEType, "video/") && source.MIMEType != "application/vnd.apple.mpegurl" {
			continue
		}
		videoSources = append(videoSources, source)
	}
	if strings.TrimSpace(dump.URL) != "" {
		fallback := extract.MediaSource{
			Quality:         strings.ToUpper(strings.TrimSpace(dump.Ext)),
			URL:             strings.TrimSpace(dump.URL),
			Referer:         sourceReferer(dump),
			Origin:          sourceOrigin(dump),
			MIMEType:        extToMIME(strings.TrimSpace(dump.Ext)),
			Container:       strings.ToLower(strings.TrimSpace(dump.Ext)),
			DurationSeconds: dump.Duration,
			FileSizeBytes:   aggregateDumpSize(dump),
			HasAudio:        strings.HasPrefix(extToMIME(strings.TrimSpace(dump.Ext)), "audio/"),
			HasVideo:        strings.HasPrefix(extToMIME(strings.TrimSpace(dump.Ext)), "video/"),
		}
		fallback.IsProgressive = fallback.HasVideo && fallback.HasAudio
		switch {
		case strings.HasPrefix(fallback.MIMEType, "video/") || fallback.MIMEType == "application/vnd.apple.mpegurl":
			if len(videoSources) == 0 {
				videoSources = append(videoSources, fallback)
			}
		case strings.HasPrefix(fallback.MIMEType, "audio/"):
			if len(audioSources) == 0 {
				audioSources = append(audioSources, fallback)
			}
		case strings.HasPrefix(fallback.MIMEType, "image/"):
			if len(imageSources) == 0 {
				imageSources = append(imageSources, fallback)
			}
		}
	}
	videoSources = dedupeSources(videoSources)
	audioSources = dedupeAudioSources(audioSources)
	imageSources = dedupeSources(imageSources)
	sort.Slice(videoSources, func(i, j int) bool { return sourceLess(videoSources[i], videoSources[j]) })
	sort.Slice(audioSources, func(i, j int) bool { return sourceLess(audioSources[i], audioSources[j]) })
	sort.Slice(imageSources, func(i, j int) bool { return sourceLess(imageSources[i], imageSources[j]) })
	media := make([]extract.MediaItem, 0, 2)
	if len(imageSources) > 0 {
		preview := firstNonEmpty(strings.TrimSpace(dump.Thumbnail), imageSources[0].URL)
		media = append(media, extract.MediaItem{Type: "image", ThumbnailURL: preview, FileSizeBytes: sumSourceSizes(imageSources), Sources: imageSources})
	}
	if len(videoSources) > 0 {
		media = append(media, extract.MediaItem{Type: "video", ThumbnailURL: strings.TrimSpace(dump.Thumbnail), FileSizeBytes: sumSourceSizes(videoSources), Sources: videoSources})
	}
	if len(audioSources) > 0 {
		media = append(media, extract.MediaItem{Type: "audio", ThumbnailURL: strings.TrimSpace(dump.Thumbnail), FileSizeBytes: sumSourceSizes(audioSources), Sources: audioSources})
	}
	return media
}
func detectPlatform(rawURL string, dump *Dump) string {
	for _, candidate := range []string{domainPlatform(strings.TrimSpace(dump.WebpageURLDomain)), domainPlatform(parseHost(firstNonEmpty(strings.TrimSpace(dump.WebpageURL), strings.TrimSpace(dump.OriginalURL), rawURL))), extractorPlatform(strings.TrimSpace(dump.ExtractorKey)), extractorPlatform(strings.TrimSpace(dump.Extractor))} {
		if candidate != "" {
			return candidate
		}
	}
	return "generic"
}
func extractorPlatform(value string) string {
	clean := sanitizePlatformToken(value)
	if clean == "" || clean == "generic" {
		return ""
	}
	if strings.HasPrefix(clean, "youtube") || clean == "youtu" {
		return "youtube"
	}
	return clean
}
func domainPlatform(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	host = strings.TrimPrefix(host, "www.")
	if host == "" {
		return ""
	}
	parts := strings.Split(host, ".")
	if len(parts) == 1 {
		token := sanitizePlatformToken(parts[0])
		if token == "youtu" {
			return "youtube"
		}
		return token
	}
	index := len(parts) - 2
	if len(parts) >= 3 && isSecondLevelSuffix(parts[len(parts)-2]) && len(parts[len(parts)-1]) == 2 {
		index = len(parts) - 3
	}
	if index < 0 || index >= len(parts) {
		return ""
	}
	token := sanitizePlatformToken(parts[index])
	if token == "youtu" {
		return "youtube"
	}
	return token
}
func sanitizePlatformToken(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return ""
	}
	value = nonAlphaNum.ReplaceAllString(value, "")
	return value
}
func isSecondLevelSuffix(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "co", "com", "org", "net", "gov", "ac":
		return true
	default:
		return false
	}
}
func dedupeMediaItems(items []extract.MediaItem) []extract.MediaItem {
	seen := map[string]struct{}{}
	out := make([]extract.MediaItem, 0, len(items))
	for _, item := range items {
		key := item.Type + ":"
		if len(item.Sources) > 0 {
			key += item.Sources[0].URL
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, item)
	}
	return out
}
func dedupeSources(items []extract.MediaSource) []extract.MediaSource {
	seen := map[string]struct{}{}
	out := make([]extract.MediaSource, 0, len(items))
	for _, item := range items {
		if _, ok := seen[item.URL]; ok {
			continue
		}
		seen[item.URL] = struct{}{}
		out = append(out, item)
	}
	return out
}

func dedupeAudioSources(items []extract.MediaSource) []extract.MediaSource {
	seen := map[string]extract.MediaSource{}
	for _, item := range items {
		key := audioSourceKey(item)
		if key == "" {
			continue
		}
		current, ok := seen[key]
		if !ok || audioSourceScore(item) > audioSourceScore(current) {
			seen[key] = item
		}
	}

	if len(seen) == 0 {
		return items
	}

	out := make([]extract.MediaSource, 0, len(items))
	for _, item := range items {
		key := audioSourceKey(item)
		if key == "" {
			out = append(out, item)
			continue
		}
		if seen[key].URL == item.URL {
			out = append(out, item)
		}
	}
	return out
}

func audioSourceKey(item extract.MediaSource) string {
	key := strings.ToLower(strings.TrimSpace(item.Container))
	if key != "" {
		return key
	}
	key = strings.ToLower(strings.TrimSpace(item.MIMEType))
	if key != "" {
		return key
	}
	return strings.ToLower(strings.TrimSpace(item.URL))
}

func audioSourceScore(item extract.MediaSource) int64 {
	score := item.FileSizeBytes
	if item.HasAudio {
		score += 1_000_000_000
	}
	if strings.Contains(strings.ToLower(item.MIMEType), "audio/") {
		score += 10_000_000
	}
	return score
}
func variantLabel(format Format) string {
	if format.Height > 0 {
		return fmt.Sprintf("%dp", format.Height)
	}
	if quality := qualityFromVariantURL(format.URL); quality != "" {
		return quality
	}
	if note := strings.TrimSpace(format.FormatNote); note != "" {
		return note
	}
	if resolution := strings.TrimSpace(format.Resolution); resolution != "" && resolution != "audio only" {
		return resolution
	}
	if id := strings.TrimSpace(format.FormatID); id != "" {
		return id
	}
	if ext := strings.TrimSpace(format.Ext); ext != "" {
		return strings.ToUpper(ext)
	}
	return "default"
}

func qualityFromVariantURL(rawURL string) string {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	for _, token := range []string{"2160p", "1440p", "1080p", "720p", "480p", "360p", "240p", "144p"} {
		if strings.Contains(lower, token) {
			return token
		}
	}
	return ""
}

func inferredHeight(format Format) int {
	if format.Height > 0 {
		return format.Height
	}
	quality := qualityFromVariantURL(format.URL)
	quality = strings.TrimSuffix(quality, "p")
	height, _ := strconv.Atoi(quality)
	return height
}

func inferredWidth(format Format) int {
	if format.Width > 0 {
		return format.Width
	}
	switch inferredHeight(format) {
	case 2160:
		return 3840
	case 1440:
		return 2560
	case 1080:
		return 1920
	case 720:
		return 1280
	case 480:
		return 854
	case 360:
		return 640
	case 240:
		return 426
	case 144:
		return 256
	default:
		return 0
	}
}
func variantMIMEType(format Format) string {
	if mimeType := strings.TrimSpace(format.MIMEType); mimeType != "" {
		return mimeType
	}
	return extToMIME(strings.TrimSpace(format.Ext))
}

func formatDuration(dump *Dump, format Format) float64 {
	if format.Duration > 0 {
		return format.Duration
	}
	if dump != nil && dump.Duration > 0 {
		return dump.Duration
	}
	return 0
}
func extToMIME(ext string) string {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case "mp4":
		return "video/mp4"
	case "m4a":
		return "audio/mp4"
	case "webm":
		return "video/webm"
	case "mp3":
		return "audio/mpeg"
	case "jpg", "jpeg":
		return "image/jpeg"
	case "png":
		return "image/png"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	default:
		return ""
	}
}
func isAudioOnly(format Format) bool {
	video := strings.TrimSpace(format.VCodec)
	audio := strings.TrimSpace(format.ACodec)
	return strings.EqualFold(video, "none") && audio != "" && !strings.EqualFold(audio, "none")
}

func hasAudio(format Format) bool {
	codec := strings.TrimSpace(format.ACodec)
	return codec != "" && !strings.EqualFold(codec, "none")
}

func hasVideo(format Format) bool {
	codec := strings.TrimSpace(format.VCodec)
	return codec != "" && !strings.EqualFold(codec, "none")
}

func formatSize(format Format) int64 {
	if format.FileSize > 0 {
		return format.FileSize
	}
	if format.FileSizeApprox > 0 {
		return format.FileSizeApprox
	}
	return 0
}

func sourceLess(left, right extract.MediaSource) bool {
	if left.Height != right.Height {
		return left.Height > right.Height
	}
	if left.Width != right.Width {
		return left.Width > right.Width
	}
	if left.FileSizeBytes != right.FileSizeBytes {
		return left.FileSizeBytes > right.FileSizeBytes
	}
	if left.IsProgressive != right.IsProgressive {
		return left.IsProgressive
	}
	if left.FormatID != right.FormatID {
		return left.FormatID < right.FormatID
	}
	return left.URL < right.URL
}
func sumSourceSizes(items []extract.MediaSource) int64 {
	var max int64
	for _, item := range items {
		if item.FileSizeBytes > max {
			max = item.FileSizeBytes
		}
	}
	return max
}
func sumMediaSizes(items []extract.MediaItem) int64 {
	var total int64
	for _, item := range items {
		total += item.FileSizeBytes
	}
	return total
}
func aggregateDumpSize(dump *Dump) int64 {
	if dump == nil {
		return 0
	}
	var max int64
	for _, format := range dump.Formats {
		if size := formatSize(format); size > max {
			max = size
		}
	}
	for _, entry := range dump.Entries {
		if size := aggregateDumpSize(&entry); size > max {
			max = size
		}
	}
	return max
}
func parseHost(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(parsed.Hostname()))
}
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
func isUnsupportedError(stderr string, err error) bool {
	lower := strings.ToLower(strings.TrimSpace(stderr))
	if strings.Contains(lower, "unsupported url") || strings.Contains(lower, "no suitable extractor") {
		return true
	}
	return err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) && strings.Contains(strings.ToLower(err.Error()), "unsupported")
}

type limitedBuffer struct {
	buf        bytes.Buffer
	remaining  int
	overflowed bool
}

func newLimitedBuffer(limit int) *limitedBuffer { return &limitedBuffer{remaining: limit} }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.remaining <= 0 {
		b.overflowed = true
		return len(p), nil
	}
	if len(p) > b.remaining {
		_, _ = b.buf.Write(p[:b.remaining])
		b.remaining = 0
		b.overflowed = true
		return len(p), nil
	}
	n, err := b.buf.Write(p)
	b.remaining -= n
	return n, err
}

func (b *limitedBuffer) Bytes() []byte { return b.buf.Bytes() }

func validateBinaryPath(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return fmt.Errorf("yt-dlp binary path is empty")
	}
	if strings.ContainsAny(trimmed, "\r\n\t") {
		return fmt.Errorf("yt-dlp binary path contains control characters")
	}
	clean := filepath.Clean(trimmed)
	if clean == "." {
		return fmt.Errorf("invalid yt-dlp binary path")
	}
	return nil
}

func minimalEnv() []string {
	keys := []string{"PATH", "SYSTEMROOT", "WINDIR", "HOME", "TMP", "TEMP"}
	env := make([]string, 0, len(keys))
	for _, key := range keys {
		if value, ok := os.LookupEnv(key); ok && value != "" {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func sanitizeCookieHeader(value string) string {
	value = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, value)
	return strings.TrimSpace(value)
}

func sanitizeCookieToken(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	for _, r := range value {
		if !(r == '_' || r == '-' || r == '.' || r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z') {
			return ""
		}
	}
	return value
}

func sanitizeCookieValue(value string) string {
	value = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || r == ';' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, strings.TrimSpace(value))
	return value
}

func cookieDomain(rawURL string) string {
	host := parseHost(rawURL)
	if host == "" {
		return ""
	}
	parts := strings.Split(host, ".")
	if len(parts) >= 2 {
		start := len(parts) - 2
		if len(parts) >= 3 && isSecondLevelSuffix(parts[len(parts)-2]) && len(parts[len(parts)-1]) == 2 {
			start = len(parts) - 3
		}
		host = strings.Join(parts[start:], ".")
	}
	return "." + host
}

func sanitizeStat(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

func maxInt64(values ...int64) int64 {
	var max int64
	for _, value := range values {
		if value > max {
			max = value
		}
	}
	return max
}

func sourceReferer(dump *Dump) string {
	if dump == nil {
		return ""
	}
	return strings.TrimSpace(firstNonEmpty(dump.WebpageURL, dump.OriginalURL))
}

func sourceOrigin(dump *Dump) string {
	referer := sourceReferer(dump)
	if referer == "" {
		return ""
	}
	parsed, err := url.Parse(referer)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}
