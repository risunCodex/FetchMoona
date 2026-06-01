package ytdlp

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"fetchmoona/internal/extract"
)

// --- validateURL ---

func TestValidateURL_Valid(t *testing.T) {
	urls := []string{
		"https://example.com/video",
		"http://example.com/video",
		"HTTPS://EXAMPLE.COM/VIDEO",
		"Http://example.com",
	}
	for _, u := range urls {
		err := validateURL(u)
		assert.NoError(t, err, "URL %q should be valid", u)
	}
}

func TestValidateURL_InvalidScheme(t *testing.T) {
	urls := []string{
		"ftp://example.com/file",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"data:text/plain,hello",
		"rtmp://example.com/stream",
		"ssh://example.com",
		"git://example.com/repo",
	}
	for _, u := range urls {
		err := validateURL(u)
		assert.Error(t, err, "URL %q should be blocked", u)
		assert.Contains(t, err.Error(), "unsupported URL scheme")
	}
}

func TestValidateURL_Empty(t *testing.T) {
	err := validateURL("")
	assert.Error(t, err)
}

// --- domainFromURL ---

func TestDomainFromURL(t *testing.T) {
	assert.Equal(t, "example.com", domainFromURL("https://example.com/video"))
	assert.Equal(t, "example.com", domainFromURL("https://www.example.com/video"))
	assert.Equal(t, "example.com", domainFromURL("https://www.example.com/path/to/page"))
	assert.Equal(t, "example.com", domainFromURL("http://example.com:8080/path"))
	assert.Equal(t, "unknown.com", domainFromURL("not-a-url"))
	assert.Equal(t, "sub.example.com", domainFromURL("https://sub.example.com/page"))
}

// --- buildArgs ---

func TestBuildArgs(t *testing.T) {
	opts := CommandOptions{URL: "https://example.com/video"}
	args := buildArgs(opts)

	assert.Contains(t, args, "--ignore-config")
	assert.Contains(t, args, "--no-config-locations")
	assert.Contains(t, args, "--dump-single-json")
	assert.Contains(t, args, "--no-warnings")
	assert.Contains(t, args, "--no-playlist")
	assert.Contains(t, args, "--skip-download")
	assert.Contains(t, args, "--socket-timeout")
	assert.Contains(t, args, socketTimeout)
}

// --- isStreamProtocol ---

func TestIsStreamProtocol_Blocked(t *testing.T) {
	protocols := []string{"m3u8", "m3u8_native", "mss", "rtmp", "rtsp", "ism"}
	for _, p := range protocols {
		assert.True(t, isStreamProtocol(p, ""), "protocol %q should be blocked", p)
	}
}

func TestIsStreamProtocol_DASH_HTTPS(t *testing.T) {
	assert.False(t, isStreamProtocol("dash", "https://video.example.com/dash/video.mp4"))
}

func TestIsStreamProtocol_DASH_NonHTTPS(t *testing.T) {
	assert.True(t, isStreamProtocol("dash", "dash://example.com"))
}

func TestIsStreamProtocol_HTTPS(t *testing.T) {
	assert.False(t, isStreamProtocol("https", "https://example.com/video.mp4"))
}

func TestIsStreamProtocol_Unknown(t *testing.T) {
	assert.False(t, isStreamProtocol("unknown", "https://example.com/video"))
}

// --- normalizePlatform ---

func TestNormalizePlatform(t *testing.T) {
	assert.Equal(t, "youtube", normalizePlatform("youtube"))
	assert.Equal(t, "youtube", normalizePlatform("YouTube"))
	assert.Equal(t, "reddit", normalizePlatform("reddit"))
	assert.Equal(t, "soundcloud", normalizePlatform("SoundCloud"))
	assert.Equal(t, "vimeo", normalizePlatform("vimeo"))
	assert.Equal(t, "bilibili", normalizePlatform("bilibili"))
	assert.Equal(t, "twitch", normalizePlatform("twitch"))
	assert.Equal(t, "dailymotion", normalizePlatform("Dailymotion"))
}

func TestNormalizePlatform_StripSuffixes(t *testing.T) {
	assert.Equal(t, "foo", normalizePlatform("foo:tab"))
	assert.Equal(t, "bar", normalizePlatform("bar:playlist"))
}

// --- detectContentType ---

func TestDetectContentType_Empty(t *testing.T) {
	assert.Equal(t, "post", detectContentType(nil))
	assert.Equal(t, "post", detectContentType([]extract.MediaItem{}))
}

func TestDetectContentType_Video(t *testing.T) {
	items := []extract.MediaItem{{URL: "https://x.com/video.mp4", Ext: "mp4"}}
	assert.Equal(t, "video", detectContentType(items))
}

func TestDetectContentType_Audio(t *testing.T) {
	items := []extract.MediaItem{{URL: "https://x.com/audio.m4a", Ext: "m4a"}}
	assert.Equal(t, "audio", detectContentType(items))
}

func TestDetectContentType_Carousel(t *testing.T) {
	items := []extract.MediaItem{
		{URL: "https://x.com/img1.jpg", Ext: "jpg"},
		{URL: "https://x.com/img2.jpg", Ext: "jpg"},
	}
	assert.Equal(t, "carousel", detectContentType(items))
}

func TestDetectContentType_SingleImage(t *testing.T) {
	items := []extract.MediaItem{{URL: "https://x.com/img.png", Ext: "png"}}
	assert.Equal(t, "audio", detectContentType(items)) // single non-video = audio
}
