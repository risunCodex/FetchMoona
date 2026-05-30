package pinterest

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParsePinterest_Image(t *testing.T) {
	body := `<html><head>
		<meta property="og:title" content="Cool Pin Idea">
		<meta property="og:image" content="https://i.pinimg.com/236x/ab/cd/pin.jpg">
		</head><body></body></html>`

	result, err := parsePinterest(body)
	require.NoError(t, err)
	assert.Equal(t, "pinterest", result.Platform)
	assert.Equal(t, "image", result.ContentType)
	assert.Equal(t, "Cool Pin Idea", result.Title)
	require.Len(t, result.Media, 1)
	// 236x should be upgraded to originals.
	assert.Contains(t, result.Media[0].URL, "/originals/")
}

func TestParsePinterest_OrigFromPWS(t *testing.T) {
	body := `<html><body>
		<script id="__PWS_DATA__">{"orig":{"url":"https://i.pinimg.com/originals/xy/full.jpg","width":1200}}</script>
		</body></html>`

	result, err := parsePinterest(body)
	require.NoError(t, err)
	require.Len(t, result.Media, 1)
	assert.Contains(t, result.Media[0].URL, "full.jpg")
}

func TestParsePinterest_Video(t *testing.T) {
	body := `<html><head>
		<meta property="og:image" content="https://i.pinimg.com/thumb.jpg">
		</head><body>
		<script>{"url":"https://v1.pinimg.com/videos/mc/720p/clip.mp4"}</script>
		</body></html>`

	result, err := parsePinterest(body)
	require.NoError(t, err)
	assert.Equal(t, "video", result.ContentType)
	require.Len(t, result.Media, 1)
	assert.Contains(t, result.Media[0].URL, "clip.mp4")
}

func TestParsePinterest_NoMedia(t *testing.T) {
	body := `<html><head><title>nothing here</title></head><body></body></html>`
	_, err := parsePinterest(body)
	assert.Error(t, err)
}

func TestCanHandle(t *testing.T) {
	e := &Extractor{}
	assert.True(t, e.CanHandle("https://www.pinterest.com/pin/123456789/"))
	assert.True(t, e.CanHandle("https://pin.it/abc123"))
	assert.False(t, e.CanHandle("https://twitter.com/status/1"))
}
