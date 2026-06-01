package ffmpeg

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- ValidateMergeFormat ---

func TestValidateMergeFormat_Valid(t *testing.T) {
	formats := []string{"mp4", "webm", "mkv", "mov", "MP4", " WebM ", ".mkv"}
	for _, f := range formats {
		result, err := ValidateMergeFormat(f)
		require.NoError(t, err, "format %q should be valid", f)
		assert.Equal(t, strings.ToLower(strings.TrimPrefix(strings.TrimSpace(f), ".")), result)
	}
}

func TestValidateMergeFormat_EmptyDefaults(t *testing.T) {
	result, err := ValidateMergeFormat("")
	require.NoError(t, err)
	assert.Equal(t, "mp4", result)
}

func TestValidateMergeFormat_Invalid(t *testing.T) {
	formats := []string{"avi", "flv", "ts", "wmv", "xyz", "mp5"}
	for _, f := range formats {
		_, err := ValidateMergeFormat(f)
		assert.Error(t, err, "format %q should be invalid", f)
		assert.Contains(t, err.Error(), "unsupported merge format")
	}
}

func TestNormalizeFormat(t *testing.T) {
	assert.Equal(t, "mp4", NormalizeFormat("MP4"))
	assert.Equal(t, "mp4", NormalizeFormat(" mp4 "))
	assert.Equal(t, "mp4", NormalizeFormat(".mp4"))
	assert.Equal(t, "mp4", NormalizeFormat(" .MP4 "))
	assert.Equal(t, "", NormalizeFormat(""))
	assert.Equal(t, "", NormalizeFormat("   "))
}

// --- ValidateConvertFormat ---

func TestValidateConvertFormat_Video(t *testing.T) {
	formats := []string{"mp4", "webm", "mkv", "mov"}
	for _, f := range formats {
		result, err := ValidateConvertFormat(f, false)
		require.NoError(t, err, "video format %q should be valid", f)
		assert.Equal(t, f, result)
	}
}

func TestValidateConvertFormat_AudioOnly(t *testing.T) {
	formats := []string{"mp3", "m4a", "aac", "opus", "ogg", "flac", "wav"}
	for _, f := range formats {
		result, err := ValidateConvertFormat(f, true)
		require.NoError(t, err, "audio format %q should be valid", f)
		assert.Equal(t, f, result)
	}
}

func TestValidateConvertFormat_VideoDefaults(t *testing.T) {
	result, err := ValidateConvertFormat("", false)
	require.NoError(t, err)
	assert.Equal(t, "mp4", result)
}

func TestValidateConvertFormat_AudioDefaults(t *testing.T) {
	result, err := ValidateConvertFormat("", true)
	require.NoError(t, err)
	assert.Equal(t, "mp3", result)
}

func TestValidateConvertFormat_CrossMode(t *testing.T) {
	_, err := ValidateConvertFormat("mp3", false)
	assert.Error(t, err)
	_, err = ValidateConvertFormat("webm", true)
	assert.Error(t, err)
}

func TestValidateConvertFormat_Invalid(t *testing.T) {
	formats := []string{"avi", "flv", "ts", "xyz"}
	for _, f := range formats {
		_, err := ValidateConvertFormat(f, false)
		assert.Error(t, err, "format %q should be invalid for video", f)
		_, err = ValidateConvertFormat(f, true)
		assert.Error(t, err, "format %q should be invalid for audio", f)
	}
}

// --- validatePath ---

func TestValidatePath_CleanPaths(t *testing.T) {
	cleanPaths := []string{
		"/tmp/video.mp4",
		"C:\\Users\\Aria\\video.mp4",
		"output_part.mp4",
		"./file.mp4",
	}
	for _, p := range cleanPaths {
		err := validatePath(p)
		assert.NoError(t, err, "path %q should be clean", p)
	}
}

func TestValidatePath_DangerousPrefixes(t *testing.T) {
	dangerous := []string{
		"concat:file1.mp4|file2.mp4",
		"http://evil.com/steal",
		"https://evil.com/steal",
		"ftp://evil.com/steal",
		"pipe:0",
		"data:text/plain;base64,SGVsbG8",
		"crypto:foo",
		"tcp://127.0.0.1:1337",
		"udp://127.0.0.1:1337",
		"tls://evil.com",
		"CONCAT:FILE.mp4", // case-insensitive
	}
	for _, p := range dangerous {
		err := validatePath(p)
		assert.Error(t, err, "path %q should be blocked", p)
		assert.Contains(t, err.Error(), "dangerous protocol prefix")
	}
}
