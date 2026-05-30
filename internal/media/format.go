package media

import "strings"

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
