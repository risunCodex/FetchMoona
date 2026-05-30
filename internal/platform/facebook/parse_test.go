package facebook

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParse_Video(t *testing.T) {
	body := `<html><head>
		<meta property="og:title" content="Amazing Video">
		<meta property="og:image" content="https://scontent.fb.com/thumb.jpg">
		</head><body>
		<script>{"playable_url_quality_hd":"https://video.fb.com/hd.mp4","playable_url":"https://video.fb.com/sd.mp4","video_id":"123456","owner":{"name":"Page Name","id":"999"}}</script>
		</body></html>`

	result, err := parse(body, "https://www.facebook.com/watch/?v=123456")
	require.NoError(t, err)
	assert.Equal(t, "facebook", result.Platform)
	assert.Equal(t, "video", result.ContentType)
	assert.Equal(t, "Amazing Video", result.Title)
	require.GreaterOrEqual(t, len(result.Media), 2)
	assert.Equal(t, "hd", result.Media[0].Quality)
	assert.Contains(t, result.Media[0].URL, "hd.mp4")
	assert.Equal(t, "123456", result.PostID)
}

func TestParse_Reel(t *testing.T) {
	body := `<html><body>
		<script>{"playable_url":"https://video.fb.com/reel.mp4","video_id":"777"}</script>
		</body></html>`

	// Reel content type must be detected from the ORIGINAL url, not redirect.
	result, err := parse(body, "https://www.facebook.com/reel/777")
	require.NoError(t, err)
	assert.Equal(t, "reel", result.ContentType)
}

func TestParse_ShareReel(t *testing.T) {
	body := `<html><body><script>{"playable_url":"https://video.fb.com/x.mp4"}</script></body></html>`
	result, err := parse(body, "https://www.facebook.com/share/r/abc123/")
	require.NoError(t, err)
	assert.Equal(t, "reel", result.ContentType)
}

func TestParse_Photo(t *testing.T) {
	body := `<html><head>
		<meta property="og:image" content="https://scontent.fb.com/photo.jpg">
		</head><body>
		<script>{"photo_image":{"uri":"https://scontent.fb.com/full.jpg"}}</script>
		</body></html>`

	result, err := parse(body, "https://www.facebook.com/photo/?fbid=123")
	require.NoError(t, err)
	assert.Equal(t, "image", result.ContentType)
	require.GreaterOrEqual(t, len(result.Media), 1)
}

func TestParse_NoMedia(t *testing.T) {
	body := `<html><head><title>nothing</title></head><body></body></html>`
	_, err := parse(body, "https://www.facebook.com/somepost")
	assert.Error(t, err)
}

func TestContentType(t *testing.T) {
	assert.Equal(t, "reel", contentType("https://facebook.com/reel/123"))
	assert.Equal(t, "reel", contentType("https://facebook.com/share/r/abc"))
	assert.Equal(t, "video", contentType("https://facebook.com/watch/?v=1"))
	assert.Equal(t, "video", contentType("https://facebook.com/share/v/abc"))
	assert.Equal(t, "image", contentType("https://facebook.com/photo/?fbid=1"))
	assert.Equal(t, "story", contentType("https://facebook.com/stories/123"))
	assert.Equal(t, "post", contentType("https://facebook.com/randompage"))
}

func TestDetectAccessIssue(t *testing.T) {
	assert.Equal(t, accessOK, detectAccessIssue(`<html>playable_url here</html>`))
	assert.Equal(t, accessLoginRequired, detectAccessIssue(`You must log in to continue`))
	assert.Equal(t, accessAgeGate, detectAccessIssue(`This content is age-restricted`))
	assert.Equal(t, accessSensitive, detectAccessIssue(`This contains sensitive content`))
	assert.Equal(t, accessUnavailable, detectAccessIssue(`This content isn't available right now`))
}

func TestCanHandle(t *testing.T) {
	e := &Extractor{}
	assert.True(t, e.CanHandle("https://www.facebook.com/watch/?v=123"))
	assert.True(t, e.CanHandle("https://fb.watch/abc"))
	assert.False(t, e.CanHandle("https://twitter.com/status/1"))
}
