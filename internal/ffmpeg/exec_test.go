package ffmpeg

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAvailable_Found(t *testing.T) {
	if !Available() {
		t.Skip("ffmpeg not installed on this machine")
	}
	assert.NotEmpty(t, FFmpegPath())
}

func TestProbeAvailable_Found(t *testing.T) {
	if !ProbeAvailable() {
		t.Skip("ffprobe not installed on this machine")
	}
	assert.NotEmpty(t, FFprobePath())
}

func TestRun_BinaryNotFound(t *testing.T) {
	orig := ffmpegPath
	defer func() { ffmpegPath = orig }()
	ffmpegPath = ""

	_, err := Run(context.Background(), "-version")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ffmpeg binary not found")
}

func TestRunProbe_BinaryNotFound(t *testing.T) {
	orig := ffprobePath
	defer func() { ffprobePath = orig }()
	ffprobePath = ""

	_, err := RunProbe(context.Background(), "-version")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ffprobe binary not found")
}

func TestContextCancel(t *testing.T) {
	if !Available() {
		t.Skip("ffmpeg not installed on this machine")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	// Just ensure it doesn't panic.
	_, err := Run(ctx, "-version")
	_ = err
}

func TestTruncate(t *testing.T) {
	assert.Equal(t, "short", truncate("short", 10))
	assert.Equal(t, "this is a ...", truncate("this is a long string", 10))
	assert.Equal(t, "", truncate("", 10))
	assert.Equal(t, "a", truncate("a", 1))
}
