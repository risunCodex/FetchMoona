package threads

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCollectMediaURLs_Video(t *testing.T) {
	body := `<html><head>
		<meta property="og:title" content="@creator on Threads">
		<meta property="og:image" content="https://scontent.cdninstagram.com/thumb.jpg">
		</head><body>
		<script>something https:\/\/scontent.cdninstagram.com\/v\/video.mp4?token=1 more</script>
		</body></html>`

	meta := parseMetaProperties(body)
	videos, images := collectMediaURLs(body, meta)
	require.NotEmpty(t, videos)
	assert.Empty(t, images) // videos take priority
	assert.Contains(t, videos[0], "video.mp4")
}

func TestCollectMediaURLs_Images(t *testing.T) {
	body := `<html><body>
		<script>https://scontent.cdninstagram.com/v/t51/img_a.jpg?ig_cache_key=abc</script>
		<script>https://scontent.cdninstagram.com/v/t51/img_b.jpg?ig_cache_key=def</script>
		</body></html>`

	meta := parseMetaProperties(body)
	videos, images := collectMediaURLs(body, meta)
	assert.Empty(t, videos)
	require.Len(t, images, 2)
}

func TestCollectMediaURLs_FiltersNoise(t *testing.T) {
	body := `<html><body>
		<script>https://static.cdninstagram.com/rsrc.php/noise.jpg</script>
		<script>https://scontent.cdninstagram.com/v/profile_pic.jpg</script>
		<script>https://scontent.cdninstagram.com/v/real_content.jpg?ig_cache_key=x</script>
		</body></html>`

	meta := parseMetaProperties(body)
	_, images := collectMediaURLs(body, meta)
	require.Len(t, images, 1)
	assert.Contains(t, images[0], "real_content.jpg")
}

func TestParseEngagement(t *testing.T) {
	body := `<div>"like_count": 5000, "comment_count": 200, "play_count": 100000, "share_count": 50</div>`
	likes, comments, shares, views := parseEngagement(body)
	assert.Equal(t, int64(5000), likes)
	assert.Equal(t, int64(200), comments)
	assert.Equal(t, int64(50), shares)
	assert.Equal(t, int64(100000), views)
}

func TestBuildResult(t *testing.T) {
	meta := map[string]string{"og:title": "@user posted something"}
	videos := []string{"https://cdn.com/video.mp4"}
	result := buildResult("https://threads.net/@user/post/ABC", meta, videos, nil, 100, 20, 5, 5000, "https://www.threads.net/@user/post/ABC")

	assert.Equal(t, "threads", result.Platform)
	assert.Equal(t, "video", result.ContentType)
	assert.Equal(t, "user", result.Author)
	assert.Equal(t, "ABC", result.PostID)
	require.Len(t, result.Media, 1)
	assert.Contains(t, result.Media[0].URL, "video.mp4")
	require.NotNil(t, result.Engagement.Views)
	assert.Equal(t, int64(5000), *result.Engagement.Views)
}

func TestParseHumanInt(t *testing.T) {
	assert.Equal(t, int64(1500), parseHumanInt("1,500"))
	assert.Equal(t, int64(2000), parseHumanInt("2K"))
	assert.Equal(t, int64(3000000), parseHumanInt("3M"))
	assert.Equal(t, int64(42), parseHumanInt("42"))
}

func TestCanHandle(t *testing.T) {
	e := &Extractor{}
	assert.True(t, e.CanHandle("https://www.threads.net/@user/post/ABC123"))
	assert.True(t, e.CanHandle("https://threads.com/@user/post/XYZ"))
	assert.False(t, e.CanHandle("https://twitter.com/status/1"))
}

func TestNormalizeURL(t *testing.T) {
	assert.Equal(t, "https://www.threads.net/@user/post/ABC", normalizeURL("https://threads.com/@user/post/ABC"))
	assert.Equal(t, "https://www.threads.net/@user/post/ABC", normalizeURL("https://www.threads.net/@user/post/ABC"))
}
