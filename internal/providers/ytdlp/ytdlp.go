// Package ytdlp provides a universal media extractor via yt-dlp subprocess.
// It handles any URL not claimed by native platform extractors.
package ytdlp

import (
	"bytes"
	"context"
	"encoding/json"
	"fetchmoona/internal/browser"
	"fetchmoona/internal/downloader"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Extractor handles media extraction via yt-dlp subprocess.
// Registered last in the registry — only handles URLs not claimed by native extractors.
type Extractor struct {
	pool    *browser.Pool
	runRoot string
}

// NewExtractor creates a yt-dlp extractor with optional cookie pool support.
func NewExtractor(pool *browser.Pool, runRoot string) *Extractor {
	return &Extractor{pool: pool, runRoot: runRoot}
}

// Platform returns the extractor identifier.
func (e *Extractor) Platform() string { return "ytdlp" }

// CanHandle always returns true — yt-dlp is the universal catch-all.
func (e *Extractor) CanHandle(_ string) bool { return true }

// Extract runs yt-dlp to fetch media metadata for the given URL.
func (e *Extractor) Extract(ctx context.Context, rawURL string) (*downloader.Result, error) {
	if !Available() {
		return nil, downloader.Upstream("ytdlp: yt-dlp binary not found in PATH", nil)
	}

	opts := CommandOptions{URL: rawURL}

	// Try to get cookie from pool based on URL domain.
	if e.pool != nil {
		domain := domainFromURL(rawURL)
		if acc, ok := e.pool.Get(domain); ok {
			opts.CookieHeader = acc.RawHeader
		}
	}

	data, err := runCommand(ctx, opts, e.runRoot)
	if err != nil {
		return nil, err
	}

	dump, err := decodeDump(data)
	if err != nil {
		return nil, downloader.Upstream(fmt.Sprintf("ytdlp: failed to parse output: %v", err), nil)
	}

	result := mapToResult(dump)

	if len(result.Media) == 0 {
		return nil, downloader.NoMedia()
	}

	return result, nil
}

// classifyError maps yt-dlp subprocess failures to structured extract errors.
func classifyError(ctx context.Context, err error, stderr string) error {
	lower := strings.ToLower(stderr)

	// Context errors.
	if ctx.Err() == context.DeadlineExceeded || strings.Contains(lower, "timed out") || strings.Contains(lower, "timeout") {
		return downloader.Timeout("ytdlp: extraction timed out")
	}
	if ctx.Err() == context.Canceled {
		return ctx.Err()
	}

	// Auth required.
	authPatterns := []string{
		"sign in to confirm",
		"login required",
		"private video",
		"this video is private",
		"members-only",
		"join this channel",
		"age-restricted",
	}
	for _, p := range authPatterns {
		if strings.Contains(lower, p) {
			return downloader.AuthRequired()
		}
	}

	// Unsupported URL.
	if strings.Contains(lower, "unsupported url") || strings.Contains(lower, "no suitable extractor") {
		return downloader.Unsupported("ytdlp: unsupported URL")
	}

	// Upstream failures.
	upstreamPatterns := []string{
		"unable to download webpage",
		"http error 429",
		"http error 500",
		"http error 502",
		"http error 503",
		"http error 504",
		"connection refused",
		"connection reset",
		"name or service not known",
	}
	for _, p := range upstreamPatterns {
		if strings.Contains(lower, p) {
			return downloader.Upstream("ytdlp: "+truncateStderr(stderr), err)
		}
	}

	// Generic failure.
	msg := truncateStderr(stderr)
	if msg == "" {
		msg = err.Error()
	}
	return downloader.Upstream("ytdlp: "+msg, err)
}

// truncateStderr returns the first meaningful line of stderr, capped at 200 chars.
func truncateStderr(stderr string) string {
	stderr = strings.TrimSpace(stderr)
	if stderr == "" {
		return ""
	}
	// Take first non-empty line.
	lines := strings.SplitN(stderr, "\n", 5)
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "WARNING:") {
			if len(line) > 200 {
				return line[:200]
			}
			return line
		}
	}
	if len(stderr) > 200 {
		return stderr[:200]
	}
	return stderr
}

// Dump mirrors yt-dlp's --dump-single-json output structure.
type Dump struct {
	ID               string   `json:"id"`
	Type             string   `json:"_type"`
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
	Formats          []Format `json:"formats"`
	// Entries holds playlist/carousel children. Instagram sidecars often land here
	// even with --no-playlist because the page itself is multi-item media.
	Entries []*Dump `json:"entries"`
}

// Format represents a single media format from yt-dlp.
type Format struct {
	FormatID       string `json:"format_id"`
	URL            string `json:"url"`
	Ext            string `json:"ext"`
	FormatNote     string `json:"format_note"`
	Resolution     string `json:"resolution"`
	VCodec         string `json:"vcodec"`
	ACodec         string `json:"acodec"`
	Protocol       string `json:"protocol"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
	FileSize       int64  `json:"filesize"`
	FileSizeApprox int64  `json:"filesize_approx"`
}

// decodeDump parses yt-dlp JSON output into a Dump struct.
func decodeDump(data []byte) (*Dump, error) {
	var d Dump
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// mapToResult converts a yt-dlp Dump into the unified downloader.Result.
func mapToResult(d *Dump) *downloader.Result {
	result := &downloader.Result{
		Platform:       normalizePlatform(d.Extractor),
		ExtractProfile: downloader.ProfileExternal,
		PostID:         d.ID,
		Title:          d.Title,
		Author:         d.Uploader,
		AuthorID:       d.UploaderID,
		Thumbnail:      d.Thumbnail,
		Duration:       d.Duration,
		Media:          []downloader.MediaItem{},
	}

	// Engagement stats.
	if d.ViewCount > 0 {
		result.Engagement.Views = downloader.Int64Ptr(d.ViewCount)
	}
	if d.LikeCount > 0 {
		result.Engagement.Likes = downloader.Int64Ptr(d.LikeCount)
	}
	if d.CommentCount > 0 {
		result.Engagement.Comments = downloader.Int64Ptr(d.CommentCount)
	}
	if d.RepostCount > 0 {
		result.Engagement.Shares = downloader.Int64Ptr(d.RepostCount)
	}

	// Playlist/carousel: one best item per entry (partial success OK).
	if len(d.Entries) > 0 {
		seenURL := make(map[string]bool)
		for _, entry := range d.Entries {
			if entry == nil {
				continue
			}
			if result.Author == "" {
				result.Author = entry.Uploader
			}
			if result.AuthorID == "" {
				result.AuthorID = entry.UploaderID
			}
			if result.Thumbnail == "" {
				result.Thumbnail = entry.Thumbnail
			}
			if result.Duration <= 0 && entry.Duration > 0 {
				result.Duration = entry.Duration
			}
			item, ok := bestEntryMedia(entry)
			if !ok || seenURL[item.URL] {
				continue
			}
			seenURL[item.URL] = true
			result.Media = append(result.Media, item)
		}
	} else {
		result.Media = collectMediaItems(d)
	}

	result.ContentType = detectContentType(result.Media)
	return result
}

// bestEntryMedia picks one downloadable media item from a playlist child.
// Prefer progressive/merged video formats; fall back to thumbnail stills.
func bestEntryMedia(d *Dump) (downloader.MediaItem, bool) {
	items := collectMediaItems(d)
	for _, item := range items {
		if item.URL == "" || item.Quality == "audio" {
			continue
		}
		return item, true
	}
	thumb := strings.TrimSpace(d.Thumbnail)
	if thumb != "" {
		ext := downloader.ExtFromURL(thumb)
		if ext == "" {
			ext = "jpg"
		}
		return downloader.MediaItem{
			Quality: "image",
			URL:     thumb,
			Ext:     ext,
		}, true
	}
	return downloader.MediaItem{}, false
}

// collectMediaItems filters, sorts, and maps yt-dlp formats to MediaItems.
// Pairs video-only formats with best audio for auto-merge.
func collectMediaItems(d *Dump) []downloader.MediaItem {
	seen := make(map[string]bool)

	// First pass: find best audio-only format.
	var bestAudio *Format
	for i := range d.Formats {
		f := &d.Formats[i]
		if f.URL == "" || isStreamProtocol(f.Protocol, f.URL) {
			continue
		}
		hasVideo := f.VCodec != "" && f.VCodec != "none"
		hasAudio := f.ACodec != "" && f.ACodec != "none"
		if hasAudio && !hasVideo {
			if bestAudio == nil || audioScore(f) > audioScore(bestAudio) {
				bestAudio = f
			}
		}
	}

	type scored struct {
		item  downloader.MediaItem
		score int
	}
	var candidates []scored

	// Second pass: collect progressive + video-only (paired with audio).
	for _, f := range d.Formats {
		if f.URL == "" || isStreamProtocol(f.Protocol, f.URL) {
			continue
		}
		if strings.Contains(strings.ToLower(f.FormatNote), "storyboard") {
			continue
		}
		if seen[f.URL] {
			continue
		}
		seen[f.URL] = true

		hasVideo := f.VCodec != "" && f.VCodec != "none"
		hasAudio := f.ACodec != "" && f.ACodec != "none"

		if !hasVideo {
			continue // audio-only handled separately
		}

		size := f.FileSize
		if size <= 0 {
			size = f.FileSizeApprox
		}

		ext := f.Ext
		if ext == "" {
			ext = downloader.ExtFromURL(f.URL)
		}
		if ext == "" {
			ext = "mp4"
		}

		quality := downloader.QualityLabel(f.Width, f.Height, true)

		item := downloader.MediaItem{
			Quality:  quality,
			URL:      f.URL,
			Ext:      ext,
			Width:    f.Width,
			Height:   f.Height,
			FileSize: size,
		}

		if hasVideo && hasAudio {
			// Progressive — no merge needed.
			item.NeedsMerge = false
		} else if hasVideo && !hasAudio && bestAudio != nil {
			// Video-only — pair with best audio for auto-merge.
			item.NeedsMerge = true
			item.AudioURL = bestAudio.URL
			item.Ext = "mp4" // merge always outputs mp4 regardless of source
		} else {
			// Video-only but no audio available — still include.
			item.NeedsMerge = false
		}

		s := f.Height
		if hasVideo && hasAudio {
			s += 5000 // prefer progressive at same resolution
		}
		if item.NeedsMerge {
			s += 10000 // DASH high-quality > progressive low-quality
		}
		candidates = append(candidates, scored{item: item, score: s})
	}

	// Sort by score descending (best quality first).
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].score > candidates[j].score
	})

	// Deduplicate by quality label (keep best per resolution).
	seenQuality := make(map[string]bool)
	var items []downloader.MediaItem
	for _, c := range candidates {
		key := c.item.Quality
		if c.item.NeedsMerge {
			key += "_merge"
		}
		if seenQuality[key] {
			continue
		}
		seenQuality[key] = true
		items = append(items, c.item)
	}

	// Append best audio as standalone option.
	if bestAudio != nil {
		ext := bestAudio.Ext
		if ext == "" {
			ext = "m4a"
		}
		size := bestAudio.FileSize
		if size <= 0 {
			size = bestAudio.FileSizeApprox
		}
		items = append(items, downloader.MediaItem{
			Quality:  "audio",
			URL:      bestAudio.URL,
			Ext:      ext,
			FileSize: size,
		})
	}

	// Fallback: if no formats matched, use top-level URL.
	if len(items) == 0 && d.URL != "" {
		ext := d.Ext
		if ext == "" {
			ext = downloader.ExtFromURL(d.URL)
		}
		if ext == "" {
			ext = "mp4"
		}
		items = append(items, downloader.MediaItem{
			Quality: "best",
			URL:     d.URL,
			Ext:     ext,
		})
	}

	return items
}

// audioScore ranks audio formats (higher = better).
func audioScore(f *Format) int {
	score := 0
	size := f.FileSize
	if size <= 0 {
		size = f.FileSizeApprox
	}
	score += int(size / 1024) // prefer larger (higher bitrate)
	// Prefer m4a/mp4 over webm for compatibility.
	if f.Ext == "m4a" || f.Ext == "mp4" {
		score += 1000
	}
	return score
}

// isStreamProtocol returns true for protocols that can't be directly downloaded.
// Note: "dash" with a direct HTTPS URL is still downloadable (common on YouTube).
func isStreamProtocol(proto string, url string) bool {
	lower := strings.ToLower(proto)
	switch lower {
	case "m3u8", "m3u8_native", "mss", "rtmp", "rtsp", "ism":
		return true
	case "dash":
		// YouTube DASH formats have direct HTTPS URLs — still downloadable.
		return !strings.HasPrefix(strings.ToLower(url), "https://")
	}
	return false
}

// normalizePlatform converts yt-dlp extractor names to clean platform identifiers.
func normalizePlatform(extractor string) string {
	name := strings.ToLower(strings.TrimSpace(extractor))
	// Common normalizations.
	switch {
	case strings.Contains(name, "youtube"):
		return "youtube"
	case strings.Contains(name, "instagram"):
		return "instagram"
	case strings.Contains(name, "reddit"):
		return "reddit"
	case strings.Contains(name, "soundcloud"):
		return "soundcloud"
	case strings.Contains(name, "vimeo"):
		return "vimeo"
	case strings.Contains(name, "bilibili"):
		return "bilibili"
	case strings.Contains(name, "twitch"):
		return "twitch"
	case strings.Contains(name, "dailymotion"):
		return "dailymotion"
	}
	// Strip common suffixes.
	name = strings.TrimSuffix(name, ":tab")
	name = strings.TrimSuffix(name, ":playlist")
	return name
}

// detectContentType determines content type from media items.
func detectContentType(items []downloader.MediaItem) string {
	if len(items) == 0 {
		return "post"
	}
	if len(items) > 1 {
		return "carousel"
	}
	ext := strings.ToLower(items[0].Ext)
	switch ext {
	case "mp4", "webm", "mkv", "mov":
		return "video"
	case "mp3", "m4a", "opus", "ogg", "flac", "wav":
		return "audio"
	case "jpg", "jpeg", "png", "webp", "gif":
		return "image"
	default:
		if items[0].Quality == "audio" {
			return "audio"
		}
		return "post"
	}
}

const (
	maxOutputBytes     = 8 << 20  // 8 MB max stdout
	maxCookieBytes     = 16 << 10 // 16 KB max cookie file
	socketTimeout      = "30"
	extractorRetries   = "3"
	retrySleep         = "extractor:1"
	poolAcquireTimeout = 30 * time.Second
)

// ytdlpPool limits concurrent yt-dlp processes to prevent OOM.
// Buffered channel acts as a semaphore: fill to acquire, drain to release.
var ytdlpPool = make(chan struct{}, 8)

// Cached yt-dlp binary path â€” resolved once on first use.
var (
	ytdlpBinaryPath string
	ytdlpBinaryOnce sync.Once
)

// CommandOptions configures the yt-dlp subprocess invocation.
type CommandOptions struct {
	CookieHeader string // raw Cookie header value (optional)
	URL          string
}

// buildArgs constructs yt-dlp CLI arguments for metadata-only extraction.
func buildArgs(opts CommandOptions) []string {
	args := []string{
		"--ignore-config",
		"--no-config-locations",
		"--dump-single-json",
		"--no-warnings",
		"--no-playlist",
		"--skip-download",
		"--ignore-no-formats-error",
		"--socket-timeout", socketTimeout,
		"--extractor-retries", extractorRetries,
		"--retry-sleep", retrySleep,
	}
	return args
}

// validateURL checks that the URL uses an allowed scheme before passing to yt-dlp.
func validateURL(rawURL string) error {
	lower := strings.ToLower(rawURL)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return fmt.Errorf("ytdlp: unsupported URL scheme (only http/https allowed)")
	}
	return nil
}

// runCommand executes yt-dlp and returns stdout bytes.
// Applies context deadline, output cap, and minimal environment.
func runCommand(ctx context.Context, opts CommandOptions, runRoot string) ([]byte, error) {
	if err := validateURL(opts.URL); err != nil {
		return nil, err
	}

	// Acquire process pool slot with timeout to limit concurrent yt-dlp processes.
	select {
	case ytdlpPool <- struct{}{}:
		defer func() { <-ytdlpPool }() // Release slot on exit
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(poolAcquireTimeout):
		return nil, downloader.Upstream("yt-dlp: too many concurrent processes, try again later", nil)
	}

	binary, err := findBinary()
	if err != nil {
		return nil, err
	}

	args := buildArgs(opts)

	// Cookie file handling.
	if opts.CookieHeader != "" {
		cf, err := writeCookieFile(opts.URL, opts.CookieHeader, runRoot)
		if err == nil {
			defer os.Remove(cf) // cleanup even on panic
			args = append(args, "--cookies", cf)
		}
	}

	// URL goes last after -- separator.
	args = append(args, "--", opts.URL)

	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = minimalEnv()
	if runRoot != "" {
		runDir := filepath.Join(runRoot, "ytdlp-run")
		if err := os.MkdirAll(runDir, 0o700); err == nil {
			cmd.Dir = runDir
		}
	}

	// Set platform-specific process attributes (e.g., process group on Windows).
	setProcAttr(cmd)

	// Use a limited reader for stdout to prevent unbounded memory usage.
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("ytdlp: stdout pipe: %w", err)
	}
	limitedReader := io.LimitReader(stdoutPipe, int64(maxOutputBytes))

	// Stderr is small (error messages only), use a buffer.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	// Start the command.
	if err := cmd.Start(); err != nil {
		return nil, classifyError(ctx, err, "")
	}

	out, readErr := io.ReadAll(limitedReader)

	// Wait for command to finish.
	waitErr := cmd.Wait()

	if readErr != nil {
		return nil, fmt.Errorf("ytdlp: reading stdout: %w", readErr)
	}
	if waitErr != nil {
		return nil, classifyError(ctx, waitErr, stderr.String())
	}

	return out, nil
}

// findBinary locates the yt-dlp executable (cached after first successful lookup).
func findBinary() (string, error) {
	// If already cached, return immediately.
	if ytdlpBinaryPath != "" {
		return ytdlpBinaryPath, nil
	}

	// Try to find the binary.
	var path string
	var err error

	// Check env override.
	if p := os.Getenv("YTDLP_PATH"); p != "" {
		if _, statErr := os.Stat(p); statErr == nil {
			path = p
		}
	}

	// PATH lookup if not found via env.
	if path == "" {
		for _, name := range []string{"yt-dlp", "yt-dlp.exe"} {
			if p, lookErr := exec.LookPath(name); lookErr == nil {
				path = p
				break
			}
		}
	}

	// If found, cache it.
	if path != "" {
		ytdlpBinaryOnce.Do(func() {
			ytdlpBinaryPath = path
		})
		return ytdlpBinaryPath, nil
	}

	// Not found â€” don't cache the failure, return error.
	err = fmt.Errorf("ytdlp: yt-dlp not found in PATH (install from https://github.com/yt-dlp/yt-dlp)")
	return "", err
}

// writeCookieFile writes a Netscape-format cookie file from a raw Cookie header.
// Returns the temp file path.
func writeCookieFile(rawURL, cookieHeader, runRoot string) (string, error) {
	if len(cookieHeader) > maxCookieBytes {
		cookieHeader = cookieHeader[:maxCookieBytes]
		// Truncate at the last semicolon boundary to avoid splitting mid-value.
		if idx := strings.LastIndex(cookieHeader, ";"); idx > 0 {
			cookieHeader = cookieHeader[:idx]
		}
	}

	domain := domainFromURL(rawURL)

	dir := filepath.Join(runRoot, "ytdlp-cookies")
	if runRoot == "" {
		dir = filepath.Join(os.TempDir(), "fetchmoona-ytdlp-cookies")
	}
	os.MkdirAll(dir, 0o700)

	f, err := os.CreateTemp(dir, "cookies-*.txt")
	if err != nil {
		return "", err
	}
	defer f.Close()

	// Netscape cookie file header.
	f.WriteString("# Netscape HTTP Cookie File\n")

	// Parse name=value pairs from raw header.
	cookieHeader = strings.ReplaceAll(cookieHeader, "\n", ";")
	for _, part := range strings.Split(cookieHeader, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		eq := strings.IndexByte(part, '=')
		if eq <= 0 {
			continue
		}
		name := strings.TrimSpace(part[:eq])
		value := strings.TrimSpace(part[eq+1:])
		name = strings.Map(func(r rune) rune {
			if r == '\t' || r == '\n' || r == '\r' {
				return -1
			}
			return r
		}, name)
		value = strings.Map(func(r rune) rune {
			if r == '\t' || r == '\n' || r == '\r' {
				return -1
			}
			return r
		}, value)
		if name == "" {
			continue
		}
		// domain \t flag \t path \t secure \t expiry \t name \t value
		fmt.Fprintf(f, ".%s\tTRUE\t/\tTRUE\t0\t%s\t%s\n", domain, name, value)
	}

	os.Chmod(f.Name(), 0o600)
	return f.Name(), nil
}

// domainFromURL extracts the base domain from a URL (strips www.).
func domainFromURL(rawURL string) string {
	start := strings.Index(rawURL, "://")
	if start < 0 {
		return "unknown.com"
	}
	host := rawURL[start+3:]
	if i := strings.IndexByte(host, '/'); i >= 0 {
		host = host[:i]
	}
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	host = strings.TrimPrefix(host, "www.")
	return host
}

// Available reports whether yt-dlp is installed and accessible.
func Available() bool {
	_, err := findBinary()
	return err == nil
}

// BinaryPath returns the resolved yt-dlp path, or empty if not found.
func BinaryPath() string {
	p, err := findBinary()
	if err != nil || p == "" {
		return ""
	}
	return filepath.Base(p)
}

func minimalEnv() []string {
	keys := []string{"PATH", "HOME", "USERPROFILE", "SYSTEMROOT", "WINDIR", "TEMP", "TMP"}
	env := make([]string, 0, len(keys))
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		}
	}
	return env
}
