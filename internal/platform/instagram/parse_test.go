package instagram

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseGraphQLMedia_Video(t *testing.T) {
	m := graphQLMedia{
		ID:         "123",
		Shortcode:  "ABC123",
		Typename:   "GraphVideo",
		IsVideo:    true,
		VideoURL:   "https://scontent.cdninstagram.com/v/reel.mp4?token=1",
		DisplayURL: "https://scontent.cdninstagram.com/thumb.jpg",
		Owner: struct {
			Username string `json:"username"`
			FullName string `json:"full_name"`
			ID       string `json:"id"`
		}{Username: "reeler", FullName: "Reel Maker", ID: "7777"},
	}
	m.Dimensions.Width = 1080
	m.Dimensions.Height = 1920
	m.VideoViewCount = 250000
	m.PreviewLike.Count = 34000
	m.CommentCount.Count = 890

	result := parseGraphQLMedia(m)
	assert.Equal(t, "instagram", result.Platform)
	assert.Equal(t, "video", result.ContentType)
	assert.Equal(t, "ABC123", result.PostID)
	assert.Equal(t, "reeler", result.Author)
	assert.Equal(t, "7777", result.AuthorID)
	require.Len(t, result.Media, 1)
	assert.Contains(t, result.Media[0].URL, "reel.mp4")
	assert.Equal(t, "mp4", result.Media[0].Ext)
	assert.Equal(t, 1080, result.Media[0].Width)

	require.NotNil(t, result.Engagement.Views)
	assert.Equal(t, int64(250000), *result.Engagement.Views)
	require.NotNil(t, result.Engagement.Likes)
	assert.Equal(t, int64(34000), *result.Engagement.Likes)
}

func TestParseGraphQLMedia_Carousel(t *testing.T) {
	m := graphQLMedia{
		ID:         "456",
		Shortcode:  "XYZ789",
		Typename:   "GraphSidecar",
		DisplayURL: "https://scontent.cdninstagram.com/first.jpg",
		Owner: struct {
			Username string `json:"username"`
			FullName string `json:"full_name"`
			ID       string `json:"id"`
		}{Username: "photog"},
	}
	m.Sidecar.Edges = []struct {
		Node graphQLSidecarNode `json:"node"`
	}{
		{Node: graphQLSidecarNode{DisplayURL: "https://cdn.com/a.jpg", Typename: "GraphImage"}},
		{Node: graphQLSidecarNode{DisplayURL: "https://cdn.com/b.jpg", Typename: "GraphImage"}},
		{Node: graphQLSidecarNode{IsVideo: true, VideoURL: "https://cdn.com/c.mp4", Typename: "GraphVideo"}},
	}
	m.Sidecar.Edges[0].Node.Dimensions.Width = 1080
	m.Sidecar.Edges[0].Node.Dimensions.Height = 1080

	result := parseGraphQLMedia(m)
	assert.Equal(t, "carousel", result.ContentType)
	require.Len(t, result.Media, 3)
	assert.Equal(t, "jpg", result.Media[0].Ext)
	assert.Equal(t, "mp4", result.Media[2].Ext)
}

func TestParseGraphQLMedia_NoMedia(t *testing.T) {
	m := graphQLMedia{} // empty, no ID
	result := parseGraphQLMedia(m)
	// Still returns a result but with empty media
	assert.Empty(t, result.Media)
}

func TestParseInternalMedia_Video(t *testing.T) {
	item := internalMediaItem{
		ID:        "999",
		Code:      "DEF456",
		MediaType: 2,
		User: struct {
			Username string `json:"username"`
			FullName string `json:"full_name"`
			ID       string `json:"id"`
		}{Username: "vidmaker", ID: "111"},
		PlayCount: 50000,
		LikeCount: 3000,
	}
	item.VideoVersions = []struct {
		Width  int    `json:"width"`
		Height int    `json:"height"`
		URL    string `json:"url"`
	}{
		{Width: 720, Height: 1280, URL: "https://cdn.com/720.mp4"},
		{Width: 1080, Height: 1920, URL: "https://cdn.com/1080.mp4"},
	}

	result := parseInternalMedia(item)
	assert.Equal(t, "video", result.ContentType)
	assert.Equal(t, "vidmaker", result.Author)
	require.Len(t, result.Media, 1)
	assert.Contains(t, result.Media[0].URL, "1080.mp4") // best quality
	require.NotNil(t, result.Engagement.Views)
	assert.Equal(t, int64(50000), *result.Engagement.Views)
}

func TestShortcodeToMediaID(t *testing.T) {
	// Known conversion: "CrBxCJOLiPx" → some large number
	id, err := shortcodeToMediaID("B")
	require.NoError(t, err)
	assert.Equal(t, "1", id)

	id, err = shortcodeToMediaID("BA")
	require.NoError(t, err)
	assert.Equal(t, "64", id)
}

func TestCanHandle(t *testing.T) {
	e := &Extractor{}
	assert.True(t, e.CanHandle("https://www.instagram.com/p/ABC123/"))
	assert.True(t, e.CanHandle("https://instagram.com/reel/XYZ/"))
	assert.True(t, e.CanHandle("https://www.instagram.com/user/reel/XYZ/"))
	assert.False(t, e.CanHandle("https://twitter.com/status/1"))
}

func TestExtractCSRFToken(t *testing.T) {
	assert.Equal(t, "abc123", extractCSRFToken("sessionid=x; csrftoken=abc123; ds_user_id=1"))
	assert.Equal(t, "", extractCSRFToken("sessionid=x; other=y"))
}
