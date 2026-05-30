package media

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDetectFromExt(t *testing.T) {
	tests := []struct {
		ext      string
		wantMIME string
		wantCat  Category
		wantOK   bool
	}{
		{"mp4", "video/mp4", Video, true},
		{"MP4", "video/mp4", Video, true},
		{".mp4", "video/mp4", Video, true},
		{"webm", "video/webm", Video, true},
		{"mp3", "audio/mpeg", Audio, true},
		{"m4a", "audio/mp4", Audio, true},
		{"jpg", "image/jpeg", Image, true},
		{"png", "image/png", Image, true},
		{"webp", "image/webp", Image, true},
		{"xyz", "", Unknown, false},
		{"", "", Unknown, false},
	}
	for _, tt := range tests {
		f, ok := DetectFromExt(tt.ext)
		assert.Equal(t, tt.wantOK, ok, "ext=%q", tt.ext)
		if ok {
			assert.Equal(t, tt.wantMIME, f.MIME, "ext=%q", tt.ext)
			assert.Equal(t, tt.wantCat, f.Category, "ext=%q", tt.ext)
		}
	}
}

func TestDetectFromURL(t *testing.T) {
	f, ok := DetectFromURL("https://cdn.example.com/video/clip.mp4?token=abc")
	assert.True(t, ok)
	assert.Equal(t, "video/mp4", f.MIME)

	f, ok = DetectFromURL("https://cdn.example.com/img.webp")
	assert.True(t, ok)
	assert.Equal(t, Image, f.Category)

	_, ok = DetectFromURL("https://cdn.example.com/noext")
	assert.False(t, ok)
}

func TestMIMEFromExt(t *testing.T) {
	assert.Equal(t, "video/mp4", MIMEFromExt("mp4", ""))
	assert.Equal(t, "audio/mpeg", MIMEFromExt("mp3", ""))
	assert.Equal(t, "application/octet-stream", MIMEFromExt("xyz", "application/octet-stream"))
}

func TestCategoryFromExt(t *testing.T) {
	assert.Equal(t, Video, CategoryFromExt("mp4"))
	assert.Equal(t, Audio, CategoryFromExt("mp3"))
	assert.Equal(t, Image, CategoryFromExt("jpg"))
	assert.Equal(t, Unknown, CategoryFromExt("bin"))
}

func TestIsFormats(t *testing.T) {
	assert.True(t, IsVideoFormat("mp4"))
	assert.True(t, IsAudioFormat("mp3"))
	assert.True(t, IsImageFormat("png"))
	assert.False(t, IsVideoFormat("mp3"))
	assert.False(t, IsAudioFormat("jpg"))
}

func TestIsKnownExt(t *testing.T) {
	assert.True(t, IsKnownExt("mp4"))
	assert.True(t, IsKnownExt("flac"))
	assert.False(t, IsKnownExt("xyz"))
}

func TestMuxerName(t *testing.T) {
	assert.Equal(t, "ipod", MuxerName("m4a"))
	assert.Equal(t, "adts", MuxerName("aac"))
	assert.Equal(t, "mp4", MuxerName("mp4"))
	assert.Equal(t, "webm", MuxerName("webm"))
}

func TestExtFromURL(t *testing.T) {
	assert.Equal(t, "mp4", ExtFromURL("https://x.com/v/clip.mp4?t=1"))
	assert.Equal(t, "jpg", ExtFromURL("https://x.com/img.jpg"))
	assert.Equal(t, "", ExtFromURL("https://x.com/noext"))
	assert.Equal(t, "png", ExtFromURL("https://x.com/path/file.png#frag"))
}

func TestExtOrDefault(t *testing.T) {
	assert.Equal(t, "mp4", ExtOrDefault("https://x.com/v.mp4", "bin"))
	assert.Equal(t, "bin", ExtOrDefault("https://x.com/noext", "bin"))
	assert.Equal(t, "bin", ExtOrDefault("https://x.com/file.xyz123", "bin"))
}

func TestCategoryString(t *testing.T) {
	assert.Equal(t, "video", Video.String())
	assert.Equal(t, "audio", Audio.String())
	assert.Equal(t, "image", Image.String())
	assert.Equal(t, "unknown", Unknown.String())
}
