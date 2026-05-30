package extract

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockExtractor for testing
type mockExtractor struct {
	platform string
	handles  func(string) bool
	extract  func(ctx context.Context, url string) (*Result, error)
}

func (m *mockExtractor) Platform() string          { return m.platform }
func (m *mockExtractor) CanHandle(url string) bool { return m.handles(url) }
func (m *mockExtractor) Extract(ctx context.Context, url string) (*Result, error) {
	return m.extract(ctx, url)
}

func TestRegistry_Detect(t *testing.T) {
	tw := &mockExtractor{platform: "twitter", handles: func(u string) bool { return u == "https://x.com/test" }}
	fb := &mockExtractor{platform: "facebook", handles: func(u string) bool { return u == "https://facebook.com/test" }}

	reg := NewRegistry(60*time.Second, tw, fb)

	ext, ok := reg.Detect("https://x.com/test")
	assert.True(t, ok)
	assert.Equal(t, "twitter", ext.Platform())

	ext, ok = reg.Detect("https://facebook.com/test")
	assert.True(t, ok)
	assert.Equal(t, "facebook", ext.Platform())

	_, ok = reg.Detect("https://unknown.com/test")
	assert.False(t, ok)
}

func TestRegistry_Extract_Success(t *testing.T) {
	tw := &mockExtractor{
		platform: "twitter",
		handles:  func(u string) bool { return true },
		extract: func(ctx context.Context, url string) (*Result, error) {
			return &Result{Platform: "twitter", ContentType: "video", Media: []MediaItem{{URL: "http://example.com/v.mp4", Quality: "720p", Ext: "mp4"}}}, nil
		},
	}

	reg := NewRegistry(60*time.Second, tw)
	result, err := reg.Extract(context.Background(), "https://x.com/test")
	require.NoError(t, err)
	assert.Equal(t, "twitter", result.Platform)
	assert.Len(t, result.Media, 1)
}

func TestRegistry_Extract_Unsupported(t *testing.T) {
	reg := NewRegistry(60 * time.Second)
	_, err := reg.Extract(context.Background(), "https://unknown.com/test")
	require.Error(t, err)

	var extractErr *ExtractError
	assert.ErrorAs(t, err, &extractErr)
	assert.Equal(t, KindUnsupported, extractErr.Kind)
}

func TestRegistry_Extract_Timeout(t *testing.T) {
	slow := &mockExtractor{
		platform: "slow",
		handles:  func(u string) bool { return true },
		extract: func(ctx context.Context, url string) (*Result, error) {
			select {
			case <-time.After(5 * time.Second):
				return &Result{}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}

	reg := NewRegistry(100*time.Millisecond, slow)
	_, err := reg.Extract(context.Background(), "https://slow.com/test")
	require.Error(t, err)

	var extractErr *ExtractError
	assert.ErrorAs(t, err, &extractErr)
	assert.Equal(t, KindTimeout, extractErr.Kind)
}
