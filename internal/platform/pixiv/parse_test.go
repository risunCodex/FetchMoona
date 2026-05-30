package pixiv

import (
	"testing"

	"fetchmoona/internal/media"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseIllustMeta(t *testing.T) {
	body := `{"error":false,"body":{
		"illustId":"98765432",
		"illustTitle":"Beautiful artwork",
		"illustType":0,
		"userId":"12345",
		"userName":"ArtistName",
		"pageCount":3,
		"viewCount":50000,
		"bookmarkCount":8000,
		"likeCount":6000,
		"commentCount":120
	}}`

	result := parseIllustMeta(body)
	assert.Equal(t, "pixiv", result.Platform)
	assert.Equal(t, "image", result.ContentType)
	assert.Equal(t, "Beautiful artwork", result.Title)
	assert.Equal(t, "ArtistName", result.Author)
	assert.Equal(t, "12345", result.AuthorID)
	assert.Equal(t, "98765432", result.PostID)

	require.NotNil(t, result.Engagement.Views)
	assert.Equal(t, int64(50000), *result.Engagement.Views)
	require.NotNil(t, result.Engagement.Likes)
	assert.Equal(t, int64(6000), *result.Engagement.Likes)
}

func TestParseIllustMeta_Ugoira(t *testing.T) {
	body := `{"body":{"illustId":"111","illustTitle":"Animation","illustType":2,"userName":"Animator"}}`
	result := parseIllustMeta(body)
	assert.Equal(t, "ugoira", result.ContentType)
}

func TestParsePages(t *testing.T) {
	body := `{"error":false,"body":[
		{"urls":{"original":"https://i.pximg.net/img-original/img/p0.png"}},
		{"urls":{"original":"https://i.pximg.net/img-original/img/p1.png"}},
		{"urls":{"original":"https://i.pximg.net/img-original/img/p2.jpg"}}
	]}`

	_, items := parsePages(body)
	require.Len(t, items, 3)
	assert.Equal(t, "original", items[0].Quality)
	assert.Contains(t, items[0].URL, "p0.png")
	assert.Equal(t, "png", items[0].Ext)
	assert.Equal(t, "jpg", items[2].Ext)
}

func TestParsePages_Empty(t *testing.T) {
	_, items := parsePages(`{"body":[]}`)
	assert.Empty(t, items)
}

func TestCanHandle(t *testing.T) {
	e := &Extractor{}
	assert.True(t, e.CanHandle("https://www.pixiv.net/en/artworks/98765432"))
	assert.True(t, e.CanHandle("https://www.pixiv.net/artworks/123"))
	assert.False(t, e.CanHandle("https://twitter.com/status/1"))
}

func TestUnescape(t *testing.T) {
	assert.Equal(t, "a/b/c", media.UnescapeJSON(`a\/b\/c`))
}
