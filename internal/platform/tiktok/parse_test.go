package tiktok

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseTikwm_Video(t *testing.T) {
	body := `{"code":0,"data":{
		"id":"7234567890",
		"title":"Funny dance video",
		"cover":"https://p16.tikwm.com/cover.jpg",
		"duration":15,
		"play":"https://v16.tikwm.com/play.mp4",
		"hdplay":"https://v16.tikwm.com/hd.mp4",
		"wmplay":"https://v16.tikwm.com/wm.mp4",
		"music":"https://sf16.tikwm.com/music.mp3",
		"play_count":1000000,
		"digg_count":50000,
		"comment_count":1200,
		"share_count":800,
		"author":{"unique_id":"dancer123","nickname":"Dancer"}
	}}`

	result, err := parseTikwm(body)
	require.NoError(t, err)
	assert.Equal(t, "tiktok", result.Platform)
	assert.Equal(t, "video", result.ContentType)
	assert.Equal(t, "Funny dance video", result.Title)
	assert.Equal(t, "Dancer", result.Author)
	assert.Equal(t, "dancer123", result.AuthorID)
	assert.Equal(t, "7234567890", result.PostID)

	// HD should be first.
	require.GreaterOrEqual(t, len(result.Media), 3)
	assert.Equal(t, "hd", result.Media[0].Quality)
	assert.Contains(t, result.Media[0].URL, "hd.mp4")

	require.NotNil(t, result.Engagement.Views)
	assert.Equal(t, int64(1000000), *result.Engagement.Views)
	require.NotNil(t, result.Engagement.Likes)
	assert.Equal(t, int64(50000), *result.Engagement.Likes)
}

func TestParseTikwm_Slideshow(t *testing.T) {
	body := `{"code":0,"data":{
		"id":"7111",
		"title":"Photo slideshow",
		"images":["https://p16.tikwm.com/img1.jpg","https://p16.tikwm.com/img2.jpg","https://p16.tikwm.com/img3.jpg"],
		"author":{"unique_id":"photog","nickname":"Photographer"}
	}}`

	result, err := parseTikwm(body)
	require.NoError(t, err)
	assert.Equal(t, "carousel", result.ContentType)
	require.Len(t, result.Media, 3)
	assert.Contains(t, result.Media[0].URL, "img1.jpg")
}

func TestParseTikwm_NoMedia(t *testing.T) {
	body := `{"code":-1,"msg":"url parse error"}`
	_, err := parseTikwm(body)
	assert.Error(t, err)
}

func TestCanHandle(t *testing.T) {
	e := &Extractor{}
	assert.True(t, e.CanHandle("https://www.tiktok.com/@user/video/123"))
	assert.True(t, e.CanHandle("https://vm.tiktok.com/abc123"))
	assert.False(t, e.CanHandle("https://twitter.com/status/123"))
}
