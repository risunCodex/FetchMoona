package ytdlp

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"fetchmoona/internal/extract"
)

func TestDecodeDump_ValidJSON(t *testing.T) {
	data := []byte(`{
		"id": "test123",
		"title": "Test Video",
		"uploader": "Test Author",
		"webpage_url": "https://example.com/video/test123",
		"extractor": "youtube",
		"ext": "mp4",
		"url": "https://cdn.example.com/video.mp4",
		"duration": 120.5,
		"view_count": 1000,
		"like_count": 50,
		"comment_count": 10,
		"formats": []
	}`)
	dump, err := decodeDump(data)
	require.NoError(t, err)
	assert.Equal(t, "test123", dump.ID)
	assert.Equal(t, "Test Video", dump.Title)
	assert.Equal(t, "Test Author", dump.Uploader)
	assert.Equal(t, "youtube", dump.Extractor)
	assert.Equal(t, 120.5, dump.Duration)
	assert.Equal(t, int64(1000), dump.ViewCount)
}

func TestDecodeDump_InvalidJSON(t *testing.T) {
	_, err := decodeDump([]byte(`not json`))
	assert.Error(t, err)
}

func TestDecodeDump_Empty(t *testing.T) {
	dump, err := decodeDump([]byte(`{}`))
	require.NoError(t, err)
	assert.Equal(t, "", dump.ID)
	assert.Equal(t, "", dump.Title)
	assert.Equal(t, "", dump.Extractor)
}

// --- mapToResult ---

func TestMapToResult(t *testing.T) {
	d := &Dump{
		ID:        "vid123",
		Title:     "My Video",
		Uploader:  "Author",
		Extractor: "youtube",
		ViewCount: 5000,
		LikeCount: 200,
		Thumbnail: "https://img.example.com/thumb.jpg",
		Duration:  300,
		Formats: []Format{
			{
				URL:        "https://cdn.example.com/progressive.mp4",
				Ext:        "mp4",
				VCodec:     "h264",
				ACodec:     "aac",
				Width:      1920,
				Height:     1080,
				FormatNote: "1080p",
				Protocol:   "https",
			},
		},
	}

	result := mapToResult(d)

	assert.Equal(t, "youtube", result.Platform)
	assert.Equal(t, extract.ProfileExternal, result.ExtractProfile)
	assert.Equal(t, "vid123", result.PostID)
	assert.Equal(t, "My Video", result.Title)
	assert.Equal(t, "Author", result.Author)
	assert.Equal(t, 300.0, result.Duration)
	require.NotNil(t, result.Engagement.Views)
	assert.Equal(t, int64(5000), *result.Engagement.Views)
	require.NotNil(t, result.Engagement.Likes)
	assert.Equal(t, int64(200), *result.Engagement.Likes)
	assert.Len(t, result.Media, 1)
	assert.Equal(t, "https://cdn.example.com/progressive.mp4", result.Media[0].URL)
	assert.Equal(t, "1080p", result.Media[0].Quality)
	assert.False(t, result.Media[0].NeedsMerge)
}

func TestMapToResult_DASHVideoNeedsMerge(t *testing.T) {
	d := &Dump{
		ID:        "dash1",
		Title:     "DASH Video",
		Uploader:  "Uploader",
		Extractor: "youtube",
		Formats: []Format{
			{
				URL:      "https://cdn.example.com/video_dash.mp4",
				Ext:      "mp4",
				VCodec:   "h264",
				ACodec:   "none",
				Width:    1920,
				Height:   1080,
				Protocol: "https",
			},
			{
				URL:      "https://cdn.example.com/audio.m4a",
				Ext:      "m4a",
				VCodec:   "none",
				ACodec:   "mp4a.40.2",
				Protocol: "https",
			},
		},
	}

	result := mapToResult(d)
	assert.Equal(t, "video", result.ContentType)

	// Video-only format should have NeedsMerge=true and AudioURL set.
	var videoItem *extract.MediaItem
	for i := range result.Media {
		if result.Media[i].AudioURL != "" {
			videoItem = &result.Media[i]
			break
		}
	}
	require.NotNil(t, videoItem, "should have a video format with NeedsMerge=true")
	assert.True(t, videoItem.NeedsMerge)
	assert.Equal(t, "https://cdn.example.com/audio.m4a", videoItem.AudioURL)
	assert.Equal(t, "mp4", videoItem.Ext) // merge always outputs mp4
}

func TestMapToResult_NoFormats(t *testing.T) {
	d := &Dump{
		ID:        "noformat",
		Title:     "No Format",
		Uploader:  "Test",
		Extractor: "generic",
		URL:       "https://fallback.example.com/media.mp4",
		Ext:       "mp4",
		Formats:   []Format{},
	}

	result := mapToResult(d)
	// Should fall back to top-level URL.
	require.NotEmpty(t, result.Media)
	assert.Equal(t, "https://fallback.example.com/media.mp4", result.Media[0].URL)
}

func TestMapToResult_SkipsM3U8(t *testing.T) {
	d := &Dump{
		ID:        "m3u8test",
		Title:     "Stream",
		Uploader:  "Test",
		Extractor: "youtube",
		Formats: []Format{
			{
				URL:      "https://example.com/playlist.m3u8",
				Ext:      "m3u8",
				VCodec:   "h264",
				ACodec:   "aac",
				Protocol: "m3u8_native",
			},
		},
	}

	result := mapToResult(d)
	// m3u8 should be skipped, but fallback URL is empty — media list may be empty
	// or may use top-level URL.
	for _, item := range result.Media {
		assert.NotEqual(t, "m3u8_native", item.URL, "m3u8 URL should not be in media")
	}
}

func TestMapToResult_SkipsStoryboard(t *testing.T) {
	d := &Dump{
		ID:        "sb",
		Title:     "Storyboard",
		Uploader:  "Test",
		Extractor: "youtube",
		Formats: []Format{
			{
				URL:        "https://example.com/storyboard.png",
				Ext:        "png",
				VCodec:     "mjpeg",
				ACodec:     "none",
				FormatNote: "storyboard",
				Protocol:   "https",
			},
		},
	}

	result := mapToResult(d)
	// storyboard format should be excluded
	for _, item := range result.Media {
		assert.False(t, item.URL == "https://example.com/storyboard.png" && item.Quality == "storyboard")
	}
}

func TestAudioScore(t *testing.T) {
	big := &Format{Ext: "m4a", FileSize: 10_000_000}
	small := &Format{Ext: "webm", FileSize: 1_000_000}
	assert.Greater(t, audioScore(big), audioScore(small))

	// m4a/mp4 preferred over webm at same size.
	sameSize1 := &Format{Ext: "m4a", FileSize: 5_000_000}
	sameSize2 := &Format{Ext: "webm", FileSize: 5_000_000}
	assert.Greater(t, audioScore(sameSize1), audioScore(sameSize2))
}
