package extract

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"fetchmoona/internal/api/middleware"
)

type Kind string

type StreamProfile string

const (
	StreamProfileImage             StreamProfile = "image"
	StreamProfileAudioOnly         StreamProfile = "audio_only"
	StreamProfileVideoOnlyAdaptive StreamProfile = "video_only_adaptive"
	StreamProfileVideoOnlyProg     StreamProfile = "video_only_progressive"
	StreamProfileMuxedProg         StreamProfile = "muxed_progressive"
	StreamProfileMuxedAdaptive     StreamProfile = "muxed_adaptive"
)

const (
	KindInvalidInput        Kind = "invalid_input"
	KindUnsupportedPlatform Kind = "unsupported_platform"
	KindAuthRequired        Kind = "auth_required"
	KindUpstreamFailure     Kind = "upstream_failure"
	KindExtractionFailed    Kind = "extraction_failed"
	KindDownloadFailed      Kind = "download_failed"
	KindMergeFailed         Kind = "merge_failed"
	KindConvertFailed       Kind = "convert_failed"
	KindTimeout             Kind = "timeout"
	KindInternal            Kind = "internal"
	KindRateLimited         Kind = "rate_limited"
)

type AppError struct {
	Kind      Kind
	Code      string
	Message   string
	Retryable bool
	Err       error
}

var (
	ErrInvalidInput        = &AppError{Kind: KindInvalidInput}
	ErrUnsupportedPlatform = &AppError{Kind: KindUnsupportedPlatform}
	ErrAuthRequired        = &AppError{Kind: KindAuthRequired}
	ErrUpstreamFailure     = &AppError{Kind: KindUpstreamFailure}
	ErrExtractionFailed    = &AppError{Kind: KindExtractionFailed}
	ErrDownloadFailed      = &AppError{Kind: KindDownloadFailed}
	ErrMergeFailed         = &AppError{Kind: KindMergeFailed}
	ErrConvertFailed       = &AppError{Kind: KindConvertFailed}
	ErrTimeout             = &AppError{Kind: KindTimeout}
	ErrInternal            = &AppError{Kind: KindInternal}
)

type Result struct {
	SourceURL      string      `json:"source_url"`
	Platform       string      `json:"platform"`
	ExtractProfile string      `json:"extract_profile,omitempty"`
	ContentType    string      `json:"content_type"`
	Visibility     string      `json:"visibility,omitempty"`
	Title          string      `json:"title,omitempty"`
	Author         Author      `json:"author,omitempty"`
	Filename       string      `json:"filename,omitempty"`
	Engagement     Engagement  `json:"engagement,omitempty"`
	FileSizeBytes  int64       `json:"file_size_bytes,omitempty"`
	Media          []MediaItem `json:"media"`
}

type Author struct {
	Name   string `json:"name,omitempty"`
	Handle string `json:"handle,omitempty"`
}

type Engagement struct {
	Views     int64 `json:"views,omitempty"`
	Likes     int64 `json:"likes,omitempty"`
	Comments  int64 `json:"comments,omitempty"`
	Shares    int64 `json:"shares,omitempty"`
	Bookmarks int64 `json:"bookmarks,omitempty"`
}

type MediaItem struct {
	Index         int           `json:"index"`
	Type          string        `json:"type"`
	Filename      string        `json:"filename,omitempty"`
	ThumbnailURL  string        `json:"thumbnail_url,omitempty"`
	FileSizeBytes int64         `json:"file_size_bytes,omitempty"`
	Sources       []MediaSource `json:"sources"`
}

type MediaSource struct {
	FormatID        string  `json:"format_id,omitempty"`
	Quality         string  `json:"quality,omitempty"`
	URL             string  `json:"url"`
	Referer         string  `json:"referer,omitempty"`
	Origin          string  `json:"origin,omitempty"`
	MIMEType        string  `json:"mime_type,omitempty"`
	Protocol        string  `json:"protocol,omitempty"`
	Container       string  `json:"container,omitempty"`
	VideoCodec      string  `json:"video_codec,omitempty"`
	AudioCodec      string  `json:"audio_codec,omitempty"`
	Width           int     `json:"width,omitempty"`
	Height          int     `json:"height,omitempty"`
	DurationSeconds float64       `json:"duration_seconds,omitempty"`
	FileSizeBytes   int64         `json:"file_size_bytes,omitempty"`
	StreamProfile   StreamProfile `json:"stream_profile,omitempty"`
	HasAudio        bool          `json:"has_audio"`
	HasVideo        bool    `json:"has_video"`
	IsProgressive   bool    `json:"is_progressive"`
	NeedsProxy      bool    `json:"needs_proxy,omitempty"`
}

type ExtractOptions struct {
	CookieHeader string
	UseAuth      bool
}

type URLValidator interface {
	Validate(ctx context.Context, rawURL string) (*url.URL, error)
}

type Extractor interface {
	Match(rawURL string) bool
	Extract(ctx context.Context, rawURL string, opts ExtractOptions) (*Result, error)
}

type UniversalExtractor interface {
	Extract(ctx context.Context, rawURL string, opts ExtractOptions) (*Result, error)
}

type Service interface {
	Extract(ctx context.Context, rawURL string, opts ExtractOptions) (*Result, error)
}

type Entry struct {
	Platform  string
	Extractor Extractor
}

type Registry struct{ entries []Entry }

// CircuitBreaker guards extractor calls per platform.
type CircuitBreaker interface {
	Call(platform string, fn func() error) error
}

type service struct {
	registry  *Registry
	universal UniversalExtractor
	validator URLValidator
	cache     Cache
	cb        CircuitBreaker
	logger    *slog.Logger
}

func (e *AppError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return string(e.Kind)
}

func (e *AppError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}
func (e *AppError) Is(target error) bool {
	other, ok := target.(*AppError)
	return ok && e.Kind != "" && e.Kind == other.Kind
}
func Wrap(kind Kind, message string, err error) *AppError {
	return &AppError{Kind: kind, Code: defaultCode(kind), Message: message, Retryable: defaultRetryable(kind), Err: err}
}

func WrapCode(kind Kind, code, message string, retryable bool, err error) *AppError {
	if strings.TrimSpace(code) == "" {
		code = defaultCode(kind)
	}
	return &AppError{Kind: kind, Code: code, Message: message, Retryable: retryable, Err: err}
}
func AsAppError(err error) *AppError {
	var appErr *AppError
	if errors.As(err, &appErr) {
		return appErr
	}
	return nil
}
func IsKind(err error, kind Kind) bool { return errors.Is(err, &AppError{Kind: kind}) }

func SafeMessage(err error) string {
	appErr := AsAppError(err)
	if appErr == nil {
		return "internal server error"
	}
	if appErr.Message != "" {
		return appErr.Message
	}
	switch appErr.Kind {
	case KindInvalidInput:
		return "invalid input"
	case KindUnsupportedPlatform:
		return "platform is not supported"
	case KindAuthRequired:
		return "authentication is required"
	case KindUpstreamFailure:
		return "upstream request failed"
	case KindExtractionFailed:
		return "extraction failed"
	case KindDownloadFailed:
		return "download failed"
	case KindMergeFailed:
		return "merge failed"
	case KindConvertFailed:
		return "conversion failed"
	case KindTimeout:
		return "operation timed out"
	default:
		return "internal server error"
	}
}

func (e *AppError) CodeValue() string {
	if e == nil {
		return string(KindInternal)
	}
	if strings.TrimSpace(e.Code) != "" {
		return e.Code
	}
	return defaultCode(e.Kind)
}

func defaultCode(kind Kind) string {
	switch kind {
	case KindInvalidInput:
		return "invalid_input"
	case KindUnsupportedPlatform:
		return "unsupported_platform"
	case KindAuthRequired:
		return "auth_required"
	case KindUpstreamFailure:
		return "upstream_failure"
	case KindExtractionFailed:
		return "extract_failed"
	case KindDownloadFailed:
		return "download_failed"
	case KindMergeFailed:
		return "merge_failed"
	case KindConvertFailed:
		return "convert_failed"
	case KindTimeout:
		return "timeout"
	default:
		return "internal"
	}
}

func defaultRetryable(kind Kind) bool {
	switch kind {
	case KindUpstreamFailure, KindDownloadFailed, KindTimeout:
		return true
	default:
		return false
	}
}

func NewRegistry(entries ...Entry) *Registry {
	copyEntries := make([]Entry, 0, len(entries))
	for _, entry := range entries {
		if entry.Extractor != nil && entry.Platform != "" {
			copyEntries = append(copyEntries, entry)
		}
	}
	return &Registry{entries: copyEntries}
}

func (r *Registry) Resolve(rawURL string) (Extractor, string, error) {
	if r == nil {
		return nil, "", Wrap(KindInternal, "extractor registry is nil", nil)
	}
	for _, entry := range r.entries {
		if entry.Extractor.Match(rawURL) {
			return entry.Extractor, entry.Platform, nil
		}
	}
	return nil, "", nil
}

func NewService(registry *Registry, universal UniversalExtractor, validator URLValidator, cache Cache, loggers ...*slog.Logger) Service {
	return &service{registry: registry, universal: universal, validator: validator, cache: cache, logger: fallbackLogger(loggers...)}
}

func (s *service) Extract(ctx context.Context, rawURL string, opts ExtractOptions) (*Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, Wrap(KindInvalidInput, "url is required", nil)
	}
	if s.validator != nil {
		if _, err := s.validator.Validate(ctx, rawURL); err != nil {
			return nil, Wrap(KindInvalidInput, "invalid url", err)
		}
	} else {
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return nil, Wrap(KindInvalidInput, "invalid url", err)
		}
	}
	var extractor Extractor
	var platform string
	var err error
	if s.registry != nil {
		extractor, platform, err = s.registry.Resolve(rawURL)
		if err != nil {
			return nil, err
		}
	}
	normalizedOpts := normalizeOptions(opts)
	cacheKey := CacheKey(rawURL, normalizedOpts)
	if s.cache != nil {
		cached, ok, err := s.cache.Get(cacheKey)
		if err == nil && ok {
			s.logInfo(ctx, "extract_stage", slog.String("stage", "cache_hit"), slog.String("url", rawURL), slog.String("platform", cached.Platform))
			return finalizeResult(cached, rawURL, cached.Platform, cached.ExtractProfile)
		}
	}
	if extractor != nil {
		s.logInfo(ctx, "extract_stage", slog.String("stage", "native_extract"), slog.String("url", rawURL), slog.String("platform", platform))
		result, err := extractor.Extract(ctx, rawURL, normalizedOpts)
		if err != nil {
			s.logWarn(ctx, "extract_stage", slog.String("stage", "native_extract_failed"), slog.String("url", rawURL), slog.String("platform", platform), slog.String("error", err.Error()))
			if appErr := AsAppError(err); appErr != nil {
				return nil, appErr
			}
			return nil, Wrap(KindExtractionFailed, "extraction failed", err)
		}
		final, err := finalizeResult(result, rawURL, platform, "native")
		if err == nil {
			applyVisibility(final, normalizedOpts)
		}
		if err == nil && s.cache != nil {
			_ = s.cache.Set(cacheKey, final)
		}
		if err == nil {
			s.logInfo(ctx, "extract_stage", slog.String("stage", "native_extract_completed"), slog.String("url", rawURL), slog.String("platform", final.Platform))
		}
		return final, err
	}
	if s.universal == nil {
		return nil, Wrap(KindUnsupportedPlatform, "platform is not supported", nil)
	}
	s.logInfo(ctx, "extract_stage", slog.String("stage", "universal_extract"), slog.String("url", rawURL), slog.String("platform", platform))
	result, err := s.universal.Extract(ctx, rawURL, normalizedOpts)
	if err != nil {
		s.logWarn(ctx, "extract_stage", slog.String("stage", "universal_extract_failed"), slog.String("url", rawURL), slog.String("error", err.Error()))
		if appErr := AsAppError(err); appErr != nil {
			return nil, appErr
		}
		return nil, Wrap(KindExtractionFailed, "extraction failed", err)
	}
	final, err := finalizeResult(result, rawURL, platform, "generic")
	if err == nil {
		applyVisibility(final, normalizedOpts)
	}
	if err == nil && s.cache != nil {
		_ = s.cache.Set(cacheKey, final)
	}
	if err == nil {
		s.logInfo(ctx, "extract_stage", slog.String("stage", "universal_extract_completed"), slog.String("url", rawURL), slog.String("platform", final.Platform))
	}
	return final, err
}

func applyVisibility(result *Result, opts ExtractOptions) {
	if result == nil {
		return
	}
	if opts.UseAuth && strings.TrimSpace(opts.CookieHeader) != "" {
		result.Visibility = "private"
		return
	}
	if strings.TrimSpace(result.Visibility) == "" || strings.EqualFold(strings.TrimSpace(result.Visibility), "unknown") {
		result.Visibility = "public"
	}
}

func finalizeResult(result *Result, rawURL, platform, extractProfile string) (*Result, error) {
	if result == nil {
		return nil, Wrap(KindExtractionFailed, "extractor returned no result", nil)
	}
	if result.Platform == "" {
		result.Platform = platform
	}
	normalizeFileSizes(result)
	if strings.TrimSpace(result.Visibility) == "" {
		result.Visibility = "unknown"
	}
	if strings.TrimSpace(result.ExtractProfile) == "" {
		result.ExtractProfile = strings.TrimSpace(extractProfile)
	}
	if result.SourceURL == "" {
		result.SourceURL = rawURL
	}
	if result.Media == nil {
		result.Media = []MediaItem{}
	}
	for i := range result.Media {
		for j := range result.Media[i].Sources {
			s := &result.Media[i].Sources[j]
			if s.StreamProfile == "" {
				s.StreamProfile = inferStreamProfile(result.Media[i].Type, s)
			}
		}
	}
	result.ContentType = normalizeContentType(result.ContentType, result.Media)
	applyFilename(result)
	return result, nil
}

func normalizeFileSizes(result *Result) {
	if result == nil {
		return
	}
	totalResultSize := int64(0)
	for i := range result.Media {
		itemTotal := int64(0)
		for j := range result.Media[i].Sources {
			size := normalizeSizeValue(result.Media[i].Sources[j].FileSizeBytes)
			result.Media[i].Sources[j].FileSizeBytes = size
			itemTotal += size
		}
		result.Media[i].FileSizeBytes = normalizeSizeValue(result.Media[i].FileSizeBytes)
		if itemTotal > 0 {
			result.Media[i].FileSizeBytes = itemTotal
		}
		totalResultSize += result.Media[i].FileSizeBytes
	}
	result.FileSizeBytes = normalizeSizeValue(result.FileSizeBytes)
	if totalResultSize > 0 {
		result.FileSizeBytes = totalResultSize
	}
}

func normalizeSizeValue(size int64) int64 {
	if size <= 1 {
		return 0
	}
	return size
}

func inferStreamProfile(itemType string, s *MediaSource) StreamProfile {
	if strings.ToLower(itemType) == "image" || strings.HasPrefix(strings.ToLower(s.MIMEType), "image/") {
		return StreamProfileImage
	}
	if s.HasVideo {
		if s.HasAudio {
			return StreamProfileMuxedProg
		}
		if s.IsProgressive {
			return StreamProfileVideoOnlyProg
		}
		return StreamProfileVideoOnlyAdaptive
	}
	if s.HasAudio {
		return StreamProfileAudioOnly
	}
	return ""
}

func FinalizeResult(result *Result, rawURL, platform, extractProfile string) (*Result, error) {
	return finalizeResult(result, rawURL, platform, extractProfile)
}

var (
	filenameURLRe        = regexp.MustCompile(`(?i)https?://\S+|www\.\S+`)
	filenameSpaceRe      = regexp.MustCompile(`\s+`)
	filenamePunctRe      = regexp.MustCompile(`[\(\){}<>:"'/\\|?*~` + "`" + `,;+=!$%^&@#]`)
	filenameUnderscoreRe = regexp.MustCompile(`_+`)
	extAllowedRe         = regexp.MustCompile(`^[a-z0-9]{2,8}$`)
)

var windowsReservedNames = map[string]struct{}{"con": {}, "prn": {}, "aux": {}, "nul": {}, "com1": {}, "com2": {}, "com3": {}, "com4": {}, "com5": {}, "com6": {}, "com7": {}, "com8": {}, "com9": {}, "lpt1": {}, "lpt2": {}, "lpt3": {}, "lpt4": {}, "lpt5": {}, "lpt6": {}, "lpt7": {}, "lpt8": {}, "lpt9": {}}

func applyFilename(result *Result) {
	if result == nil {
		return
	}
	ext := inferExtension(result)
	base := buildFilenameBase(result)
	if ext == "" {
		result.Filename = base
		applyMediaFilenames(result, base, "")
		return
	}
	result.Filename = base + "." + ext
	applyMediaFilenames(result, base, ext)
}

func applyMediaFilenames(result *Result, base string, ext string) {
	if result == nil || len(result.Media) == 0 {
		return
	}
	if len(result.Media) == 1 {
		result.Media[0].Filename = result.Filename
		return
	}
	width := len(strconv.Itoa(len(result.Media)))
	if width < 2 {
		width = 2
	}
	for i := range result.Media {
		suffix := "_" + fmt.Sprintf("%0*d", width, i+1)
		if ext == "" {
			result.Media[i].Filename = base + suffix
			continue
		}
		result.Media[i].Filename = base + suffix + "." + ext
	}
}

func buildFilenameBase(result *Result) string {
	handle := sanitizeFilenameComponent(FirstNonEmpty(result.Author.Handle, result.Author.Name, result.Platform, "unknown"))
	title := sanitizeFilenameComponent(normalizeTitleForFilename(FirstNonEmpty(result.Title, result.ContentType, "media")))
	if handle == "" {
		handle = "unknown"
	}
	if title == "" {
		title = "media"
	}
	title = truncateComponent(title, 72)
	seed := FirstNonEmpty(result.SourceURL, result.Platform+":"+title)
	hash := shortHash(seed)
	parts := []string{handle}
	parts = append(parts, title, hash, "[DownAria]")
	base := strings.Trim(strings.Join(parts, "_"), "_")
	return truncateFilename(base, 120)
}

func normalizeTitleForFilename(value string) string {
	clean := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(value, "\r", " "), "\n", " "))
	if clean == "" {
		return clean
	}
	if hashIndex := strings.Index(clean, "#"); hashIndex > 0 {
		clean = strings.TrimSpace(clean[:hashIndex])
	}
	clean = filenameSpaceRe.ReplaceAllString(clean, " ")
	return clean
}

func inferExtension(result *Result) string {
	if result == nil {
		return ""
	}
	if ext := preferredVideoExtension(result.Media); ext != "" {
		return ext
	}
	for _, item := range primaryMediaItems(result.Media) {
		for _, source := range item.Sources {
			if ext := sanitizeExtension(FirstNonEmpty(source.Container, extensionFromMIME(source.MIMEType), extensionFromURL(source.URL))); ext != "bin" {
				return ext
			}
		}
	}
	return sanitizeExtension(extensionFromContentType(result.ContentType))
}

func preferredVideoExtension(items []MediaItem) string {
	for _, item := range primaryMediaItems(items) {
		if strings.ToLower(strings.TrimSpace(item.Type)) != "video" {
			continue
		}
		for _, preferred := range []string{"mp4", "m4v", "mov", "webm"} {
			for _, source := range item.Sources {
				ext := sanitizeExtension(FirstNonEmpty(source.Container, extensionFromMIME(source.MIMEType), extensionFromURL(source.URL)))
				if ext == preferred {
					return ext
				}
			}
		}
	}
	return ""
}

func sanitizeFilenameComponent(s string) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	s = filenameURLRe.ReplaceAllString(s, " ")
	s = filenamePunctRe.ReplaceAllString(s, " ")
	s = stripUnsafeFilenameRunes(s, true)
	s = filenameSpaceRe.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, " ", "_")
	s = filenameUnderscoreRe.ReplaceAllString(s, "_")
	return strings.Trim(s, "_")
}

func SanitizeFilename(name string, fallback string) string {
	value := strings.TrimSpace(name)
	if value == "" {
		value = strings.TrimSpace(fallback)
	}
	value = strings.ReplaceAll(value, "\r", " ")
	value = strings.ReplaceAll(value, "\n", " ")
	value = filenamePunctRe.ReplaceAllString(value, " ")
	value = strings.ReplaceAll(value, "\\", "_")
	value = strings.ReplaceAll(value, "/", "_")
	value = strings.ReplaceAll(value, ":", "_")
	value = strings.ReplaceAll(value, "*", "_")
	value = strings.ReplaceAll(value, "?", "_")
	value = strings.ReplaceAll(value, "\"", "_")
	value = strings.ReplaceAll(value, "<", "_")
	value = strings.ReplaceAll(value, ">", "_")
	value = strings.ReplaceAll(value, "|", "_")
	value = stripUnsafeFilenameRunes(value, true)
	value = filenameSpaceRe.ReplaceAllString(value, " ")
	value = strings.ReplaceAll(value, " ", "_")
	value = filenameUnderscoreRe.ReplaceAllString(value, "_")
	value = strings.ReplaceAll(value, "_._", ".")
	value = strings.ReplaceAll(value, "_.", ".")
	value = strings.Trim(value, " ._")
	value = ensureSafeFilenameBase(value)
	if value == "" {
		return "download.bin"
	}
	return trimFilenameLength(value, 180)
}

func trimFilenameLength(name string, max int) string {
	if max <= 0 {
		return name
	}
	if len([]rune(name)) <= max {
		return name
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	if ext == "" {
		return string([]rune(name)[:max])
	}
	extRunes := []rune(ext)
	if len(extRunes) >= max {
		return string(append([]rune{}, extRunes[:max]...))
	}
	baseRunes := []rune(base)
	allowedBase := max - len(extRunes)
	if allowedBase <= 0 {
		return string(append([]rune{}, extRunes[:max]...))
	}
	if len(baseRunes) > allowedBase {
		baseRunes = baseRunes[:allowedBase]
	}
	return string(append(baseRunes, extRunes...))
}

func EnsureFilenameExtension(name, extension string) string {
	base := strings.TrimSpace(strings.TrimSuffix(name, filepath.Ext(name)))
	if base == "" {
		base = "output"
	}
	ext := sanitizeExtension(extension)
	if ext == "bin" {
		return base
	}
	return base + "." + ext
}

func AttachmentDisposition(filename string) string {
	filename = SanitizeFilename(filename, "download.bin")
	asciiFallback := asciiFilenameFallback(filename)
	params := map[string]string{"filename": asciiFallback}
	value := mime.FormatMediaType("attachment", params)
	if strings.TrimSpace(value) == "" {
		value = `attachment; filename="download.bin"`
	}
	encoded := encodeRFC5987(filename)
	if encoded != "" && filename != asciiFallback {
		value += "; filename*=UTF-8''" + encoded
	}
	return value
}

func stripUnsafeFilenameRunes(value string, stripEmoji bool) string {
	var builder strings.Builder
	for _, r := range value {
		switch {
		case r == 0:
			continue
		case r < 32 || r == 127:
			continue
		case unicode.IsLetter(r), unicode.IsNumber(r), unicode.IsMark(r):
			builder.WriteRune(r)
		case r == ' ' || r == '_' || r == '-' || r == '.' || r == '[' || r == ']':
			builder.WriteRune(r)
		case !stripEmoji && (unicode.IsSymbol(r) || unicode.IsPunct(r)):
			builder.WriteRune(r)
		case unicode.IsPunct(r), unicode.IsSymbol(r):
			builder.WriteRune(' ')
		default:
			builder.WriteRune(' ')
		}
	}
	return builder.String()
}

func asciiFilenameFallback(filename string) string {
	filename = strings.ToValidUTF8(strings.TrimSpace(filename), "")
	var builder strings.Builder
	for _, r := range filename {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			builder.WriteRune(r)
		case r == '.', r == '_', r == '-', r == '[', r == ']':
			builder.WriteRune(r)
		case unicode.IsSpace(r):
			builder.WriteRune('_')
		default:
			builder.WriteRune('_')
		}
	}
	value := filenameUnderscoreRe.ReplaceAllString(builder.String(), "_")
	value = strings.Trim(value, " ._")
	if value == "" {
		return "download.bin"
	}
	return ensureSafeFilenameBase(value)
}

func encodeRFC5987(value string) string {
	encoded := url.QueryEscape(value)
	encoded = strings.ReplaceAll(encoded, "+", "%20")
	return encoded
}

func ensureSafeFilenameBase(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "download.bin"
	}
	ext := filepath.Ext(trimmed)
	base := strings.TrimSpace(strings.TrimSuffix(trimmed, ext))
	if base == "" {
		base = "download"
	}
	if _, reserved := windowsReservedNames[strings.ToLower(base)]; reserved {
		base += "_file"
	}
	base = strings.Trim(base, " ._")
	if base == "" {
		base = "download"
	}
	return base + ext
}

func sanitizeExtension(ext string) string {
	ext = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(ext, ".")))
	if !extAllowedRe.MatchString(ext) {
		return "bin"
	}
	return ext
}

func shortHash(v string) string {
	sum := sha1.Sum([]byte(strings.TrimSpace(v)))
	return hex.EncodeToString(sum[:])[:6]
}

func truncateComponent(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return strings.Trim(safeTruncateUTF8(s, max), "_")
}

func truncateFilename(filename string, maxLen int) string {
	if len(filename) <= maxLen {
		return filename
	}
	return strings.Trim(safeTruncateUTF8(filename, maxLen), "_")
}

func safeTruncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && maxBytes < len(s) && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

func extensionFromMIME(mime string) string {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "video/mp4", "audio/mp4":
		return "mp4"
	case "audio/mpeg":
		return "mp3"
	case "image/jpeg":
		return "jpg"
	case "image/png":
		return "png"
	case "image/gif":
		return "gif"
	case "image/webp":
		return "webp"
	default:
		return ""
	}
}

func extensionFromURL(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(parsed.Path)), ".")
	return ext
}

func extensionFromContentType(contentType string) string {
	switch strings.ToLower(strings.TrimSpace(contentType)) {
	case "image":
		return "jpg"
	case "audio":
		return "mp3"
	default:
		return "mp4"
	}
}

func normalizeContentType(current string, media []MediaItem) string {
	current = strings.ToLower(strings.TrimSpace(current))
	if current != "" && current != "post" {
		return current
	}
	types := map[string]struct{}{}
	for _, item := range media {
		itemType := strings.ToLower(strings.TrimSpace(item.Type))
		if itemType != "" {
			types[itemType] = struct{}{}
		}
	}
	if len(types) != 1 {
		return "post"
	}
	for itemType := range types {
		switch itemType {
		case "video", "audio", "image":
			return itemType
		}
	}
	return "post"
}

func primaryMediaItems(items []MediaItem) []MediaItem {
	ordered := make([]MediaItem, 0, len(items))
	appendType := func(target string) {
		for _, item := range items {
			if strings.EqualFold(strings.TrimSpace(item.Type), target) {
				ordered = append(ordered, item)
			}
		}
	}
	appendType("video")
	appendType("audio")
	appendType("image")
	for _, item := range items {
		itemType := strings.ToLower(strings.TrimSpace(item.Type))
		if itemType != "video" && itemType != "audio" && itemType != "image" {
			ordered = append(ordered, item)
		}
	}
	if len(ordered) == 0 {
		return items
	}
	return ordered
}

func FirstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func SourceOrigin(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}

func SanitizeStat(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

func SumMediaSizes(items []MediaItem) int64 {
	var total int64
	for _, item := range items {
		total += item.FileSizeBytes
	}
	return total
}

func ContainerAndMIMEFromURL(rawURL string) (string, string) {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	switch {
	case strings.Contains(lower, ".m3u8"):
		return "m3u8", "application/vnd.apple.mpegurl"
	case strings.Contains(lower, ".mp4"):
		return "mp4", "video/mp4"
	case strings.Contains(lower, ".png"):
		return "png", "image/png"
	case strings.Contains(lower, ".webp"):
		return "webp", "image/webp"
	default:
		return "jpg", "image/jpeg"
	}
}

func ParseHumanInt(s string) int64 {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, ",", ""), " ", ""))
	if s == "" {
		return 0
	}
	re := regexp.MustCompile(`(?i)([0-9]+(?:\.[0-9]+)?)([kmb]?)`)
	m := re.FindStringSubmatch(s)
	if len(m) < 2 {
		return 0
	}
	f, _ := strconv.ParseFloat(m[1], 64)
	switch strings.ToUpper(m[2]) {
	case "K":
		f *= 1_000
	case "M":
		f *= 1_000_000
	case "B":
		f *= 1_000_000_000
	}
	return int64(f)
}

func normalizeOptions(opts ExtractOptions) ExtractOptions {
	opts.CookieHeader = strings.TrimSpace(opts.CookieHeader)
	opts.UseAuth = opts.UseAuth && opts.CookieHeader != ""
	return opts
}

func fallbackLogger(loggers ...*slog.Logger) *slog.Logger {
	if len(loggers) > 0 && loggers[0] != nil {
		return loggers[0]
	}
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

func (s *service) log(ctx context.Context, level slog.Level, message string, attrs ...slog.Attr) {
	if s == nil || s.logger == nil {
		return
	}
	attrs = append([]slog.Attr{slog.String("request_id", middleware.FromContext(ctx))}, attrs...)
	s.logger.LogAttrs(ctx, level, message, attrs...)
}

func (s *service) logInfo(ctx context.Context, msg string, attrs ...slog.Attr) {
	s.log(ctx, slog.LevelInfo, msg, attrs...)
}

func (s *service) logWarn(ctx context.Context, msg string, attrs ...slog.Attr) {
	s.log(ctx, slog.LevelWarn, msg, attrs...)
}

func (s *service) logError(ctx context.Context, msg string, attrs ...slog.Attr) {
	s.log(ctx, slog.LevelError, msg, attrs...)
}
