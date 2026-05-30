package media

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestBuildFilename_Full(t *testing.T) {
	name := BuildFilename(FilenameConfig{
		Author:   "@testuser",
		Title:    "My cool video about cats",
		PostID:   "12345",
		Platform: "twitter",
		Ext:      "mp4",
	})
	assert.Contains(t, name, "testuser")
	assert.Contains(t, name, "cool_video")
	assert.Contains(t, name, "DownAria.vercel.app")
	assert.True(t, strings.HasSuffix(name, ".mp4"))
	assert.LessOrEqual(t, len(name), 180)
}

func TestBuildFilename_NoAuthor(t *testing.T) {
	name := BuildFilename(FilenameConfig{
		Title:    "Just a title",
		PostID:   "abc",
		Platform: "tiktok",
		Ext:      "mp4",
	})
	assert.Contains(t, name, "Just_a_title")
	assert.Contains(t, name, "DownAria.vercel.app")
}

func TestBuildFilename_NoTitle(t *testing.T) {
	name := BuildFilename(FilenameConfig{
		Author:   "creator",
		PostID:   "xyz",
		Platform: "instagram",
		Ext:      "jpg",
	})
	assert.Contains(t, name, "creator")
	assert.True(t, strings.HasSuffix(name, ".jpg"))
}

func TestBuildFilename_OnlyPostID(t *testing.T) {
	name := BuildFilename(FilenameConfig{
		PostID:   "99999",
		Platform: "pixiv",
		Ext:      "png",
	})
	assert.Contains(t, name, "DownAria.vercel.app")
	assert.True(t, strings.HasSuffix(name, ".png"))
}

func TestBuildFilename_LongTitle(t *testing.T) {
	longTitle := strings.Repeat("word ", 50)
	name := BuildFilename(FilenameConfig{
		Author:   "user",
		Title:    longTitle,
		PostID:   "1",
		Platform: "fb",
		Ext:      "mp4",
	})
	assert.LessOrEqual(t, len(name), 180)
	assert.Contains(t, name, "DownAria.vercel.app")
}

func TestBuildFilename_StripsHashtags(t *testing.T) {
	name := BuildFilename(FilenameConfig{
		Title:    "Check this out #viral #trending",
		PostID:   "1",
		Platform: "tiktok",
		Ext:      "mp4",
	})
	assert.NotContains(t, name, "#")
}

func TestBuildFilename_DefaultExt(t *testing.T) {
	name := BuildFilename(FilenameConfig{PostID: "1", Platform: "x"})
	assert.True(t, strings.HasSuffix(name, ".mp4"))
}

func TestSafeFilename_Normal(t *testing.T) {
	assert.Equal(t, "video.mp4", SafeFilename("video.mp4"))
	assert.Equal(t, "my file.mp4", SafeFilename("my file.mp4"))
}

func TestSafeFilename_StripsPaths(t *testing.T) {
	assert.Equal(t, "file.txt", SafeFilename("/etc/passwd/file.txt"))
	assert.Equal(t, "file.txt", SafeFilename(`C:\Users\file.txt`))
}

func TestSafeFilename_UnsafeChars(t *testing.T) {
	assert.Equal(t, "a_b_c.mp4", SafeFilename("a<b>c.mp4"))
	assert.Equal(t, "a_b.mp4", SafeFilename("a|b.mp4"))
}

func TestSafeFilename_WindowsReserved(t *testing.T) {
	// security.SafeFilename returns error for reserved names, so we get "download"
	assert.Equal(t, "download", SafeFilename("CON.txt"))
	assert.Equal(t, "download", SafeFilename("NUL.mp4"))
	assert.Equal(t, "download", SafeFilename("COM1"))
}

func TestSafeFilename_Empty(t *testing.T) {
	assert.Equal(t, "download", SafeFilename(""))
	assert.Equal(t, "download", SafeFilename("///"))
}

func TestSafeFilename_MaxLength(t *testing.T) {
	long := strings.Repeat("a", 300) + ".mp4"
	result := SafeFilename(long)
	assert.LessOrEqual(t, len(result), 255)
}
