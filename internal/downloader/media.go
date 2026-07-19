package downloader

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"fetchmoona/internal/browser"
)

// UnescapeJSON decodes a captured JSON string value (handles \uXXXX, \/, \", \n, surrogate pairs).
func UnescapeJSON(s string) string {
	var out string
	if err := json.Unmarshal([]byte(`"`+s+`"`), &out); err == nil {
		return out
	}
	// Fallback for partially-malformed captures.
	s = strings.ReplaceAll(s, `\/`, `/`)
	s = strings.ReplaceAll(s, `\"`, `"`)
	s = strings.ReplaceAll(s, `\u0026`, "&")
	return s
}

// HTMLUnescape decodes all HTML entities (named, decimal, and hex).
func HTMLUnescape(s string) string {
	return html.UnescapeString(s)
}

// Dedupe flattens regex submatches into a unique ordered slice of group 1.
func Dedupe(matches [][]string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

// DedupeStrings returns unique strings preserving order.
func DedupeStrings(items []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, s := range items {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// Format represents a media container format.
type Format struct {
	Ext       string // file extension without dot (mp4, webm, mp3, jpg)
	MIME      string // MIME type (video/mp4, image/jpeg)
	Category  Category
	Container string // ffmpeg muxer name if different from ext (m4a→ipod)
}

// Category classifies media broadly.
type Category int

const (
	Video Category = iota
	Audio
	Image
	Unknown
)

func (c Category) String() string {
	switch c {
	case Video:
		return "video"
	case Audio:
		return "audio"
	case Image:
		return "image"
	default:
		return "unknown"
	}
}

// Known formats — the single source of truth for extension/MIME/category mapping.
var formats = map[string]Format{
	// Video
	"mp4":  {Ext: "mp4", MIME: "video/mp4", Category: Video},
	"webm": {Ext: "webm", MIME: "video/webm", Category: Video},
	"mkv":  {Ext: "mkv", MIME: "video/x-matroska", Category: Video},
	"avi":  {Ext: "avi", MIME: "video/x-msvideo", Category: Video},
	"mov":  {Ext: "mov", MIME: "video/quicktime", Category: Video},
	"flv":  {Ext: "flv", MIME: "video/x-flv", Category: Video},
	"ts":   {Ext: "ts", MIME: "video/mp2t", Category: Video},
	"m3u8": {Ext: "m3u8", MIME: "application/x-mpegURL", Category: Video},
	"mpd":  {Ext: "mpd", MIME: "application/dash+xml", Category: Video},

	// Audio
	"mp3":  {Ext: "mp3", MIME: "audio/mpeg", Category: Audio},
	"m4a":  {Ext: "m4a", MIME: "audio/mp4", Category: Audio, Container: "ipod"},
	"aac":  {Ext: "aac", MIME: "audio/aac", Category: Audio, Container: "adts"},
	"ogg":  {Ext: "ogg", MIME: "audio/ogg", Category: Audio},
	"opus": {Ext: "opus", MIME: "audio/opus", Category: Audio},
	"flac": {Ext: "flac", MIME: "audio/flac", Category: Audio},
	"wav":  {Ext: "wav", MIME: "audio/wav", Category: Audio},
	"weba": {Ext: "weba", MIME: "audio/webm", Category: Audio},

	// Image
	"jpg":  {Ext: "jpg", MIME: "image/jpeg", Category: Image},
	"jpeg": {Ext: "jpeg", MIME: "image/jpeg", Category: Image},
	"png":  {Ext: "png", MIME: "image/png", Category: Image},
	"webp": {Ext: "webp", MIME: "image/webp", Category: Image},
	"gif":  {Ext: "gif", MIME: "image/gif", Category: Image},
	"avif": {Ext: "avif", MIME: "image/avif", Category: Image},
}

// DetectFromExt returns the Format for a given file extension.
func DetectFromExt(ext string) (Format, bool) {
	ext = strings.ToLower(strings.TrimPrefix(ext, "."))
	f, ok := formats[ext]
	return f, ok
}

// DetectFromURL extracts the extension from a URL and returns its Format.
func DetectFromURL(rawURL string) (Format, bool) {
	ext := ExtFromURL(rawURL)
	if ext == "" {
		return Format{}, false
	}
	return DetectFromExt(ext)
}

// MIMEFromExt returns the MIME type for an extension, or fallback if unknown.
func MIMEFromExt(ext, fallback string) string {
	if f, ok := DetectFromExt(ext); ok {
		return f.MIME
	}
	return fallback
}

// CategoryFromExt returns the media category for an extension.
func CategoryFromExt(ext string) Category {
	if f, ok := DetectFromExt(ext); ok {
		return f.Category
	}
	return Unknown
}

// IsAudioFormat reports whether the extension is an audio-only format.
func IsAudioFormat(ext string) bool {
	return CategoryFromExt(ext) == Audio
}

// IsVideoFormat reports whether the extension is a video format.
func IsVideoFormat(ext string) bool {
	return CategoryFromExt(ext) == Video
}

// IsImageFormat reports whether the extension is an image format.
func IsImageFormat(ext string) bool {
	return CategoryFromExt(ext) == Image
}

// IsKnownExt reports whether the extension is recognized.
func IsKnownExt(ext string) bool {
	_, ok := DetectFromExt(ext)
	return ok
}

// MuxerName returns the ffmpeg muxer name for a format (e.g., "ipod" for m4a).
// Falls back to the extension itself if no special muxer is needed.
func MuxerName(ext string) string {
	if f, ok := DetectFromExt(ext); ok && f.Container != "" {
		return f.Container
	}
	return strings.ToLower(strings.TrimPrefix(ext, "."))
}

// ExtFromURL extracts the file extension from a URL path (without query/fragment).
func ExtFromURL(rawURL string) string {
	clean := rawURL
	if i := strings.IndexByte(clean, '?'); i >= 0 {
		clean = clean[:i]
	}
	if i := strings.IndexByte(clean, '#'); i >= 0 {
		clean = clean[:i]
	}
	if i := strings.LastIndexByte(clean, '.'); i >= 0 && i > strings.LastIndexByte(clean, '/') {
		ext := clean[i+1:]
		if len(ext) <= 6 {
			return strings.ToLower(ext)
		}
	}
	return ""
}

// ExtOrDefault returns the extension from a URL, or the default if not detected.
func ExtOrDefault(rawURL, def string) string {
	if ext := ExtFromURL(rawURL); ext != "" && IsKnownExt(ext) {
		return ext
	}
	return def
}

// Standard resolution tiers for quality labeling.
var resolutionTiers = []struct {
	Height int
	Label  string
}{
	{2160, "4K"},
	{1440, "2K"},
	{1080, "1080p"},
	{720, "720p"},
	{480, "480p"},
	{360, "360p"},
	{240, "240p"},
	{144, "144p"},
}

// QualityLabel generates a human-readable quality label from dimensions.
// For video: "1080p (HD)", "720p", "480p (SD)", etc.
// For images: "1080x1920", "original" if no dimensions.
func QualityLabel(width, height int, isVideo bool) string {
	if width <= 0 && height <= 0 {
		return "original"
	}
	if !isVideo {
		return fmt.Sprintf("%dx%d", width, height)
	}
	h := height
	if h <= 0 {
		h = width // fallback for square/portrait
	}
	for _, tier := range resolutionTiers {
		if h >= tier.Height {
			return tier.Label
		}
	}
	return fmt.Sprintf("%dp", h)
}

// qualityURLPattern maps a precomputed URL substring to its quality label.
// Built once at package init to avoid per-call string/slice allocation.
type qualityURLPattern struct {
	pattern string
	label   string
}

var qualityURLPatterns = func() []qualityURLPattern {
	out := make([]qualityURLPattern, 0, len(resolutionTiers)*4)
	for _, tier := range resolutionTiers {
		hs := strconv.Itoa(tier.Height)
		for _, p := range []string{"_" + hs + "p", "_" + hs + "w", "/" + hs + "x", "x" + hs + "/"} {
			out = append(out, qualityURLPattern{pattern: p, label: tier.Label})
		}
	}
	return out
}()

// QualityFromURL tries to extract a quality label from common URL patterns.
// Looks for patterns like /720x1280/, _720p, _1080w, etc.
func QualityFromURL(rawURL string) string {
	lower := strings.ToLower(rawURL)
	for _, qp := range qualityURLPatterns {
		if strings.Contains(lower, qp.pattern) {
			return qp.label
		}
	}
	return ""
}

// ParseHeight extracts the numeric height from a quality string like "1080p", "720".
func ParseHeight(quality string) int {
	s := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(quality)), "p")
	h, _ := strconv.Atoi(s)
	return h
}

// NearestTier returns the closest standard resolution tier for a given height.
func NearestTier(height int) string {
	if height <= 0 {
		return "original"
	}
	best := ""
	bestDiff := int(^uint(0) >> 1) // max int
	for _, tier := range resolutionTiers {
		diff := abs(height - tier.Height)
		if diff < bestDiff {
			bestDiff = diff
			best = tier.Label
		}
	}
	return best
}

// IsHD reports whether the height qualifies as HD (720p or above).
func IsHD(height int) bool {
	return height >= 720
}

// Dimensions holds width and height as a pair.
type Dimensions struct {
	Width  int
	Height int
}

// AspectRatio returns the simplified aspect ratio string (e.g., "16:9", "9:16", "1:1").
func (d Dimensions) AspectRatio() string {
	if d.Width <= 0 || d.Height <= 0 {
		return ""
	}
	g := gcd(d.Width, d.Height)
	return fmt.Sprintf("%d:%d", d.Width/g, d.Height/g)
}

// IsPortrait reports whether the media is taller than wide.
func (d Dimensions) IsPortrait() bool {
	return d.Height > d.Width
}

// IsLandscape reports whether the media is wider than tall.
func (d Dimensions) IsLandscape() bool {
	return d.Width > d.Height
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// StreamProfile classifies how a media source is packaged.
type StreamProfile int

const (
	ProfileProgressive StreamProfile = iota // muxed video+audio in one file
	ProfileAdaptive                         // separate streams (DASH/HLS)
	ProfileVideoOnly                        // video without audio
	ProfileAudioOnly                        // audio only
	ProfileImage                            // static image
)

func (p StreamProfile) String() string {
	switch p {
	case ProfileProgressive:
		return "progressive"
	case ProfileAdaptive:
		return "adaptive"
	case ProfileVideoOnly:
		return "video_only"
	case ProfileAudioOnly:
		return "audio_only"
	case ProfileImage:
		return "image"
	default:
		return "unknown"
	}
}

// Source represents a single downloadable media stream with full metadata.
type Source struct {
	URL       string
	Quality   string
	Ext       string
	Width     int
	Height    int
	FileSize  int64
	HasAudio  bool
	HasVideo  bool
	Protocol  string // "https", "m3u8_native", "dash"
	Container string // "mp4", "webm", "m4a"
	FormatID  string // platform-specific format identifier
	Referer   string
}

// InferProfile determines the StreamProfile from source metadata.
func (s Source) InferProfile() StreamProfile {
	if IsImageFormat(s.Ext) {
		return ProfileImage
	}
	if s.HasVideo && s.HasAudio {
		if s.Protocol == "https" || s.Protocol == "" {
			return ProfileProgressive
		}
		return ProfileAdaptive
	}
	if s.HasVideo && !s.HasAudio {
		return ProfileVideoOnly
	}
	if s.HasAudio && !s.HasVideo {
		return ProfileAudioOnly
	}
	// Guess from extension
	if IsAudioFormat(s.Ext) {
		return ProfileAudioOnly
	}
	return ProfileProgressive
}

// Selection is the result of the selector — what to download.
type Selection struct {
	Mode  SelectionMode
	Video *Source // primary video/progressive source
	Audio *Source // separate audio (only for ModeSeparate)
}

// SelectionMode describes how the selected media should be handled.
type SelectionMode int

const (
	ModeProgressive SelectionMode = iota // single file, ready to use
	ModeSeparate                         // video + audio, needs merge
	ModeAudioOnly                        // audio extraction
	ModeDirect                           // direct URL, no processing
)

func (m SelectionMode) String() string {
	switch m {
	case ModeProgressive:
		return "progressive"
	case ModeSeparate:
		return "separate"
	case ModeAudioOnly:
		return "audio_only"
	case ModeDirect:
		return "direct"
	default:
		return "unknown"
	}
}

// NeedsMerge reports whether the selection requires ffmpeg merge.
func (s Selection) NeedsMerge() bool {
	return s.Mode == ModeSeparate && s.Video != nil && s.Audio != nil
}

// SelectOptions configures the source selection.
type SelectOptions struct {
	Quality   string // target quality: "1080p", "720p", "best", "worst"
	Format    string // preferred container: "mp4", "webm"
	AudioOnly bool   // extract audio only
}

// Select picks the best source(s) from a list based on the requested quality and format.
// Returns a Selection describing what to download and whether merging is needed.
func Select(sources []Source, opts SelectOptions) Selection {
	if len(sources) == 0 {
		return Selection{}
	}

	if opts.AudioOnly {
		return selectAudio(sources)
	}

	targetHeight := ParseHeight(opts.Quality)
	container := strings.ToLower(opts.Format)

	// Try progressive first (single file with video+audio)
	if prog := pickProgressive(sources, targetHeight, container); prog != nil {
		return Selection{Mode: ModeProgressive, Video: prog}
	}

	// Try video-only + separate audio (needs merge)
	video := pickVideo(sources, targetHeight, container)
	audio := pickAudioSource(sources, container)
	if video != nil && audio != nil {
		return Selection{Mode: ModeSeparate, Video: video, Audio: audio}
	}
	if video != nil {
		return Selection{Mode: ModeProgressive, Video: video}
	}

	// Fallback: return the first source as-is
	first := sources[0]
	return Selection{Mode: ModeDirect, Video: &first}
}

func selectAudio(sources []Source) Selection {
	var best *Source
	for i := range sources {
		s := &sources[i]
		if !s.HasAudio {
			continue
		}
		if best == nil || betterAudio(s, best) {
			best = s
		}
	}
	if best == nil && len(sources) > 0 {
		best = &sources[0]
	}
	return Selection{Mode: ModeAudioOnly, Audio: best}
}

func pickProgressive(sources []Source, targetHeight int, container string) *Source {
	var best *Source
	for i := range sources {
		s := &sources[i]
		if !s.HasVideo || !s.HasAudio {
			continue
		}
		if s.Protocol != "https" && s.Protocol != "" {
			continue // skip adaptive streams
		}
		if best == nil || betterVideo(s, best, targetHeight, container) {
			best = s
		}
	}
	return best
}

func pickVideo(sources []Source, targetHeight int, container string) *Source {
	var best *Source
	for i := range sources {
		s := &sources[i]
		if !s.HasVideo {
			continue
		}
		if best == nil || betterVideo(s, best, targetHeight, container) {
			best = s
		}
	}
	return best
}

func pickAudioSource(sources []Source, container string) *Source {
	var best *Source
	for i := range sources {
		s := &sources[i]
		if !s.HasAudio || s.HasVideo {
			continue // want audio-only streams
		}
		if best == nil || betterAudio(s, best) {
			best = s
		}
	}
	return best
}

// betterVideo returns true if a is a better video choice than b.
func betterVideo(a, b *Source, targetHeight int, container string) bool {
	// Prefer matching container
	if container != "" {
		aMatch := strings.EqualFold(a.Ext, container)
		bMatch := strings.EqualFold(b.Ext, container)
		if aMatch != bMatch {
			return aMatch
		}
	}

	// Prefer closer to target height
	if targetHeight > 0 && a.Height != b.Height {
		aDiff := abs(a.Height - targetHeight)
		bDiff := abs(b.Height - targetHeight)
		if aDiff != bDiff {
			return aDiff < bDiff
		}
	}

	// Prefer https over adaptive protocols
	aProto := protocolRank(a.Protocol)
	bProto := protocolRank(b.Protocol)
	if aProto != bProto {
		return aProto < bProto
	}

	// Prefer progressive (has audio)
	if a.HasAudio != b.HasAudio {
		return a.HasAudio
	}

	// Prefer higher resolution
	if a.Height != b.Height {
		return a.Height > b.Height
	}

	// Prefer larger file (usually better quality)
	return a.FileSize > b.FileSize
}

// betterAudio returns true if a is a better audio choice than b.
func betterAudio(a, b *Source) bool {
	// Prefer m4a/mp4 audio (better compatibility)
	aM4A := a.Ext == "m4a" || a.Ext == "mp4"
	bM4A := b.Ext == "m4a" || b.Ext == "mp4"
	if aM4A != bM4A {
		return aM4A
	}

	// Prefer https
	if protocolRank(a.Protocol) != protocolRank(b.Protocol) {
		return protocolRank(a.Protocol) < protocolRank(b.Protocol)
	}

	// Prefer larger (higher bitrate)
	return a.FileSize > b.FileSize
}

func protocolRank(protocol string) int {
	switch strings.ToLower(protocol) {
	case "https", "http", "":
		return 0
	case "dash_segments":
		return 1
	case "m3u8_native", "m3u8":
		return 2
	case "dash":
		return 3
	default:
		return 4
	}
}

// FilenameConfig controls how filenames are generated.
type FilenameConfig struct {
	Author   string // @handle or display name
	Title    string // post caption or title
	PostID   string // unique post identifier
	Platform string // platform name
	Ext      string // file extension without dot
	MaxLen   int    // max total filename length (default 180)
}

// BuildFilename generates a deterministic, safe filename from media metadata.
// Pattern: {author}_{title}_{hash}_[DownAria].{ext}
// Falls back gracefully when fields are missing.
func BuildFilename(cfg FilenameConfig) string {
	if cfg.MaxLen <= 0 {
		cfg.MaxLen = 180
	}
	if cfg.Ext == "" {
		cfg.Ext = "mp4"
	}

	author := sanitizeComponent(cfg.Author, 30)
	title := sanitizeComponent(cfg.Title, 60)
	hash := shortHash(cfg.PostID, cfg.Platform, cfg.Author)

	// Build base: author_title_hash_[DownAria]
	parts := []string{}
	if author != "" {
		parts = append(parts, author)
	}
	if title != "" {
		parts = append(parts, title)
	}
	parts = append(parts, hash)
	parts = append(parts, "[DownAria.vercel.app]")

	base := strings.Join(parts, "_")

	// Truncate if needed (preserve hash + brand suffix)
	suffix := "_" + hash + "_[DownAria.vercel.app]." + cfg.Ext
	maxBase := cfg.MaxLen - len(suffix) - len("."+cfg.Ext)
	if maxBase < 10 {
		maxBase = 10
	}

	full := base + "." + cfg.Ext
	if len(full) > cfg.MaxLen {
		// Truncate the combined author_title portion
		combined := author
		if title != "" {
			if combined != "" {
				combined += "_" + title
			} else {
				combined = title
			}
		}
		if len(combined) > maxBase {
			combined = strings.TrimSpace(combined[:maxBase])
		}
		if combined != "" {
			full = combined + suffix
		} else {
			full = hash + "_[DownAria.vercel.app]." + cfg.Ext
		}
	}

	return SafeFilename(full)
}

// SafeFilename sanitizes any string into a safe filename.
func SafeFilename(name string) string {
	name = strings.Trim(strings.TrimSpace(filepath.Base(name)), ".")
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." {
		return "download"
	}
	base := name
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return "download"
	}
	for len(name) > 255 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

// sanitizeComponent cleans a single filename component (author or title).
func sanitizeComponent(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "@")

	// Remove URLs
	s = reURL.ReplaceAllString(s, "")

	// Remove hashtags
	s = reHashtag.ReplaceAllString(s, "")

	// Strip control chars and problematic punctuation
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsControl(r):
			continue
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteRune('_')
		case unicode.IsSpace(r):
			b.WriteRune(' ')
		default:
			b.WriteRune(r)
		}
	}
	s = b.String()

	// Collapse whitespace
	s = reMultiSpace.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)

	// Replace spaces with underscores for filename
	s = strings.ReplaceAll(s, " ", "_")

	// Truncate by rune count (not byte count) to preserve CJK/emoji characters
	runes := []rune(s)
	if len(runes) > maxLen {
		s = strings.TrimRight(string(runes[:maxLen]), "_")
	}
	return s
}

// shortHash generates a 6-char hex hash from the given values.
func shortHash(values ...string) string {
	h := sha1.New()
	for _, v := range values {
		h.Write([]byte(v))
	}
	return fmt.Sprintf("%x", h.Sum(nil))[:6]
}

var (
	reMultiSpace = regexp.MustCompile(`\s{2,}`)
	reURL        = regexp.MustCompile(`https?://\S+`)
	reHashtag    = regexp.MustCompile(`#\S+`)
)

// ProbeResult holds metadata from a remote file probe (HEAD/Range).
type ProbeResult struct {
	StatusCode   int
	Size         int64  // content-length in bytes, 0 if unknown
	AcceptRanges bool   // server supports byte-range requests
	ContentType  string // MIME from Content-Type header
	Filename     string // from Content-Disposition if present
}

// ProbeOption configures a probe request.
type ProbeOption func(req *browser.Request) *browser.Request

// WithReferer sets a Referer header on probe requests.
func WithReferer(ref string) ProbeOption {
	return func(req *browser.Request) *browser.Request {
		return req.Referer(ref)
	}
}

// WithHeader sets a custom header on probe requests.
func WithHeader(key, value string) ProbeOption {
	return func(req *browser.Request) *browser.Request {
		return req.Header(key, value)
	}
}

// Probe determines file size and range support using GET Range: bytes=0-0.
// This is more reliable than HEAD — many CDNs block or misreport HEAD responses.
// Only 1 byte is downloaded; body is closed immediately after reading headers.
func Probe(ctx context.Context, client *browser.Client, url string, opts ...ProbeOption) (ProbeResult, error) {
	result := ProbeResult{}

	req := client.Get(url).Header("Range", "bytes=0-0")
	for _, opt := range opts {
		req = opt(req)
	}
	resp, err := req.Send(ctx)
	if err != nil {
		return result, err
	}
	_, _ = io.CopyN(io.Discard, resp.Body, 1)
	resp.Body.Close()

	result.StatusCode = resp.StatusCode
	result.ContentType = resp.Header.Get("Content-Type")

	// Parse Content-Disposition for filename.
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		result.Filename = parseDisposition(cd)
	}

	switch resp.StatusCode {
	case 206: // Partial Content — server supports Range.
		result.AcceptRanges = true
		if cr := resp.Header.Get("Content-Range"); cr != "" {
			// Format: bytes 0-0/12345
			if i := strings.LastIndexByte(cr, '/'); i >= 0 {
				total := cr[i+1:]
				if total != "*" {
					result.Size, _ = strconv.ParseInt(total, 10, 64)
				}
			}
		}
	case 200: // Server ignored Range — no chunked download possible.
		result.AcceptRanges = false
		if cl := resp.Header.Get("Content-Length"); cl != "" {
			result.Size, _ = strconv.ParseInt(cl, 10, 64)
		}
	default:
		// Accept-Ranges header as hint even on unexpected status.
		result.AcceptRanges = strings.Contains(strings.ToLower(resp.Header.Get("Accept-Ranges")), "bytes")
		if cl := resp.Header.Get("Content-Length"); cl != "" {
			result.Size, _ = strconv.ParseInt(cl, 10, 64)
		}
	}

	return result, nil
}

// parseDisposition extracts filename from Content-Disposition header.
// Supports: filename*=UTF-8”encoded and filename="quoted".
func parseDisposition(header string) string {
	// Try RFC 5987 filename* first
	if i := strings.Index(strings.ToLower(header), "filename*="); i >= 0 {
		value := header[i+10:]
		if q := strings.IndexByte(value, ';'); q >= 0 {
			value = value[:q]
		}
		value = strings.TrimSpace(value)
		// Strip encoding prefix (e.g., UTF-8'')
		if tick := strings.Index(value, "''"); tick >= 0 {
			value = value[tick+2:]
		}
		if decoded := percentDecode(value); decoded != "" {
			return decoded
		}
	}

	// Fallback to filename="..."
	if i := strings.Index(strings.ToLower(header), "filename="); i >= 0 {
		value := header[i+9:]
		if q := strings.IndexByte(value, ';'); q >= 0 {
			value = value[:q]
		}
		value = strings.TrimSpace(value)
		value = strings.Trim(value, `"`)
		if value != "" {
			return value
		}
	}

	return ""
}

// percentDecode decodes %XX sequences in a string.
func percentDecode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			hi := unhex(s[i+1])
			lo := unhex(s[i+2])
			if hi >= 0 && lo >= 0 {
				b.WriteByte(byte(hi<<4 | lo))
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func unhex(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c - 'a' + 10)
	case c >= 'A' && c <= 'F':
		return int(c - 'A' + 10)
	default:
		return -1
	}
}

// HeadersForSource builds outbound request headers from a resolver-owned page URL.
// Example: extract https://web.facebook.com/share/r/... → media on fbcdn →
// download uses Referer=<that page URL>. No per-CDN host map.
// sourceURL must already be sanitized (see normalizeSourceURL); empty → no headers.
func HeadersForSource(sourceURL string) map[string]string {
	sourceURL = strings.TrimSpace(sourceURL)
	if sourceURL == "" {
		return nil
	}
	return map[string]string{"Referer": sourceURL}
}

// ProbeOptsForSource returns ProbeOptions that set Referer from the extract page URL.
func ProbeOptsForSource(sourceURL string) []ProbeOption {
	headers := HeadersForSource(sourceURL)
	if headers == nil {
		return nil
	}
	var opts []ProbeOption
	for k, v := range headers {
		opts = append(opts, WithHeader(k, v))
	}
	return opts
}

// trackingOriginQueryKeys are share/tracking parameters that nest or pollute
// Origin URLs without identifying the post itself.
var trackingOriginQueryKeys = map[string]struct{}{
	"rdid": {}, "share_url": {}, "fbclid": {}, "mibextid": {},
	"sfnsn": {}, "ref": {}, "refsrc": {}, "_rdr": {}, "refid": {},
	"utm_source": {}, "utm_medium": {}, "utm_campaign": {}, "utm_content": {}, "utm_term": {},
}

// CleanOriginURL removes tracking query/fragment noise from page URLs that are
// shown to users (Origin buttons, MP3 callbacks). Meaningful query keys such as
// Facebook photo fbid remain intact.
func CleanOriginURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return strings.TrimSpace(raw)
	}
	query := parsed.Query()
	changed := false
	for key := range query {
		if _, drop := trackingOriginQueryKeys[strings.ToLower(key)]; drop {
			query.Del(key)
			changed = true
		}
	}
	if parsed.Fragment != "" {
		parsed.Fragment = ""
		changed = true
	}
	if !changed {
		return parsed.String()
	}
	encoded := query.Encode()
	parsed.RawQuery = encoded
	// Prefer no trailing '?' when every query key was tracking noise.
	cleaned := parsed.String()
	if encoded == "" {
		cleaned = strings.TrimSuffix(cleaned, "?")
	}
	return cleaned
}

// normalizeSourceURL filters client-supplied page context used as CDN Referer.
// Empty is allowed (download proceeds without Referer). Non-empty must be a
// valid remote https URL — never localhost/metadata, never free-form headers.
func normalizeSourceURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if err := validateRemoteURL(raw); err != nil {
		return "", BadRequest("invalid source_url")
	}
	// Reject obvious header-injection / multi-line payloads after URL validation.
	if strings.ContainsAny(raw, "\r\n\x00") {
		return "", BadRequest("invalid source_url")
	}
	return raw, nil
}
