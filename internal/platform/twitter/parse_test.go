package twitter

import (
	"testing"

	"fetchmoona/internal/media"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseGraphQL_Video(t *testing.T) {
	body := `{
		"data":{"tweetResult":{"result":{
			"rest_id":"1234567890",
			"legacy":{
				"full_text":"Check out this video!",
				"favorite_count":150,
				"retweet_count":30,
				"reply_count":12,
				"extended_entities":{"media":[{
					"media_url_https":"https://pbs.twimg.com/media/thumb.jpg",
					"video_info":{
						"duration_millis":30000,
						"variants":[
							{"bitrate":256000,"url":"https://video.twimg.com/vid/320x180/low.mp4"},
							{"bitrate":2176000,"url":"https://video.twimg.com/vid/1280x720/high.mp4"},
							{"bitrate":832000,"url":"https://video.twimg.com/vid/640x360/mid.mp4"}
						]
					}
				}]}
			},
			"core":{"user_results":{"result":{"legacy":{"screen_name":"testuser","name":"Test User"}}}},
			"views":{"count":"5000"}
		}}}
	}`

	result, err := parseGraphQL(body)
	require.NoError(t, err)
	assert.Equal(t, "twitter", result.Platform)
	assert.Equal(t, "video", result.ContentType)
	assert.Equal(t, "Check out this video!", result.Title)
	assert.Equal(t, "testuser", result.Author)
	require.NotEmpty(t, result.Media)

	// Highest bitrate variant should be first.
	assert.Contains(t, result.Media[0].URL, "1280x720")
	assert.Equal(t, "720p", result.Media[0].Quality)
	assert.Equal(t, "mp4", result.Media[0].Ext)

	require.NotNil(t, result.Engagement.Likes)
	assert.Equal(t, int64(150), *result.Engagement.Likes)
	require.NotNil(t, result.Engagement.Views)
	assert.Equal(t, int64(5000), *result.Engagement.Views)
	assert.InDelta(t, 30.0, result.Duration, 0.01)
}

func TestParseGraphQL_Photo(t *testing.T) {
	body := `{
		"legacy":{
			"full_text":"A nice photo",
			"favorite_count":99,
			"entities":{"media":[{
				"media_url_https":"https://pbs.twimg.com/media/photo1.jpg",
				"type":"photo"
			}]}
		},
		"core":{"user_results":{"result":{"legacy":{"screen_name":"shutterbug"}}}}
	}`

	result, err := parseGraphQL(body)
	require.NoError(t, err)
	assert.Equal(t, "image", result.ContentType)
	require.Len(t, result.Media, 1)
	assert.Contains(t, result.Media[0].URL, "photo1.jpg")
	assert.Contains(t, result.Media[0].URL, "name=orig")
}

func TestParseGraphQL_NoMedia(t *testing.T) {
	body := `{"legacy":{"full_text":"Just text, no media"}}`
	_, err := parseGraphQL(body)
	assert.Error(t, err)
}

func TestParseFxTwitter_Video(t *testing.T) {
	body := `{"tweet":{
		"text":"NSFW content here",
		"author":{"name":"Some Author","screen_name":"someauthor","id":"999"},
		"media":{"videos":[{"url":"https://video.twimg.com/ext_tw_video/123/pu/vid/720x1280/abc.mp4"}]},
		"likes":2500,"retweets":400,"replies":88,"views":120000
	}}`

	result, err := parseFxTwitter(body)
	require.NoError(t, err)
	assert.Equal(t, "video", result.ContentType)
	require.Len(t, result.Media, 1)
	assert.Contains(t, result.Media[0].URL, ".mp4")
	require.NotNil(t, result.Engagement.Views)
	assert.Equal(t, int64(120000), *result.Engagement.Views)
}

func TestCanHandle(t *testing.T) {
	e := &Extractor{}
	assert.True(t, e.CanHandle("https://twitter.com/user/status/123456"))
	assert.True(t, e.CanHandle("https://x.com/user/status/123456"))
	assert.False(t, e.CanHandle("https://facebook.com/watch/123"))
	assert.False(t, e.CanHandle("https://x.com/user"))
}

func TestUnescapeJSON(t *testing.T) {
	assert.Equal(t, "a/b", media.UnescapeJSON(`a\/b`))
	assert.Equal(t, "a&b", media.UnescapeJSON(`a\u0026b`))
}
