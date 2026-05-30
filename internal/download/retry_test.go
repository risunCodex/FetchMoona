package download

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWithRetries_SucceedsFirstTry(t *testing.T) {
	calls := 0
	result, err := WithRetries(context.Background(), DefaultStrategy(), func() (int, error) {
		calls++
		return 42, nil
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, 42, result)
	assert.Equal(t, 1, calls)
}

func TestWithRetries_RetriesThenSucceeds(t *testing.T) {
	calls := 0
	strategy := RetryStrategy{MaxRetries: 5, InitialDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond, BackoffFactor: 2}
	result, err := WithRetries(context.Background(), strategy, func() (string, error) {
		calls++
		if calls < 3 {
			return "", errors.New("transient")
		}
		return "ok", nil
	}, func(error) bool { return true })
	require.NoError(t, err)
	assert.Equal(t, "ok", result)
	assert.Equal(t, 3, calls)
}

func TestWithRetries_ExhaustsRetries(t *testing.T) {
	calls := 0
	strategy := RetryStrategy{MaxRetries: 2, InitialDelay: time.Millisecond, MaxDelay: time.Millisecond, BackoffFactor: 1}
	_, err := WithRetries(context.Background(), strategy, func() (int, error) {
		calls++
		return 0, errors.New("always fails")
	}, func(error) bool { return true })
	require.Error(t, err)
	assert.Equal(t, 3, calls) // initial + 2 retries
}

func TestWithRetries_NonRetryableStops(t *testing.T) {
	calls := 0
	_, err := WithRetries(context.Background(), DefaultStrategy(), func() (int, error) {
		calls++
		return 0, errors.New("fatal")
	}, func(error) bool { return false })
	require.Error(t, err)
	assert.Equal(t, 1, calls)
}

func TestWithRetries_ContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	strategy := RetryStrategy{MaxRetries: 5, InitialDelay: 10 * time.Millisecond, MaxDelay: 10 * time.Millisecond, BackoffFactor: 1}
	calls := 0
	_, err := WithRetries(ctx, strategy, func() (int, error) {
		calls++
		return 0, errors.New("err")
	}, func(error) bool { return true })
	require.Error(t, err)
}

func TestPlanChunks(t *testing.T) {
	chunks := planChunks(10, 4)
	require.Len(t, chunks, 3)
	assert.Equal(t, ChunkInfo{Index: 0, Start: 0, End: 3}, chunks[0])
	assert.Equal(t, ChunkInfo{Index: 1, Start: 4, End: 7}, chunks[1])
	assert.Equal(t, ChunkInfo{Index: 2, Start: 8, End: 9}, chunks[2])
}

func TestPlanChunks_Exact(t *testing.T) {
	chunks := planChunks(8, 4)
	require.Len(t, chunks, 2)
	assert.Equal(t, int64(7), chunks[1].End)
}

func TestFilenameFromURL(t *testing.T) {
	assert.Equal(t, "video.mp4", filenameFromURL("https://x.com/a/b/video.mp4?token=1"))
	assert.Equal(t, "download", filenameFromURL("https://x.com/"))
	assert.Equal(t, "file.jpg", filenameFromURL("https://x.com/file.jpg"))
}

func TestConfig_WithDefaults(t *testing.T) {
	c := Config{}.withDefaults()
	assert.Equal(t, int64(2*1024*1024), c.ChunkSize)
	assert.Equal(t, 4, c.Concurrency)
	assert.Equal(t, 100*time.Second, c.StaleTimeout)
}

func TestStatus_IsTerminal(t *testing.T) {
	assert.True(t, StatusCompleted.IsTerminal())
	assert.True(t, StatusFailed.IsTerminal())
	assert.True(t, StatusCancelled.IsTerminal())
	assert.False(t, StatusDownloading.IsTerminal())
	assert.False(t, StatusQueued.IsTerminal())
}
