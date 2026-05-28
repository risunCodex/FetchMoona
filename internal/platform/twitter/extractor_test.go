package twitter

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/httputil"
)

type mockGetter struct {
	response *http.Response
	err      error
	calls    int
}

func (m *mockGetter) Get(_ context.Context, _ string, _ map[string]string) (*http.Response, error) {
	m.calls++
	return m.response, m.err
}

// Verify mockGetter implements httputil.Getter
var _ httputil.Getter = (*mockGetter)(nil)

func TestMatch(t *testing.T) {
	tests := []struct {
		url  string
		want bool
	}{
		{"https://twitter.com/user/status/123456789", true},
		{"https://www.twitter.com/user/status/123456789", true},
		{"https://x.com/user/status/123456789", true},
		{"https://www.x.com/user/status/123456789", true},
		{"https://x.com/user/status/123456789?s=20", true},
		{"https://twitter.com/user", false},
		{"https://youtube.com/watch?v=abc", false},
		{"https://tiktok.com/@user/video/123", false},
		{"", false},
		{"not a url", false},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			if got := Match(tt.url); got != tt.want {
				t.Errorf("Match(%q) = %v, want %v", tt.url, got, tt.want)
			}
		})
	}
}

func TestExtractStatusID(t *testing.T) {
	tests := []struct {
		url     string
		want    string
		wantErr bool
	}{
		{"https://twitter.com/user/status/123456789", "123456789", false},
		{"https://x.com/user/status/987654321?s=20", "987654321", false},
		{"https://twitter.com/user", "", true},
		{"not a url %%%", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			got, err := ExtractStatusID(tt.url)
			if (err != nil) != tt.wantErr {
				t.Errorf("ExtractStatusID(%q) error = %v, wantErr %v", tt.url, err, tt.wantErr)
				return
			}
			if got != tt.want {
				t.Errorf("ExtractStatusID(%q) = %q, want %q", tt.url, got, tt.want)
			}
		})
	}
}

func TestExtractVideoTweet(t *testing.T) {
	payload := `{
		"__typename": "Tweet",
		"text": "Check out this video!",
		"full_text": "Check out this video! https://t.co/abc",
		"favorite_count": 1000,
		"retweet_count": 200,
		"reply_count": 50,
		"conversation_count": 75,
		"user": {"name": "Test User", "screen_name": "testuser"},
		"media_details": [{
			"type": "video",
			"media_url_https": "https://pbs.twimg.com/media/thumb.jpg",
			"original_info": {"height": 720, "width": 1280},
			"sizes": {"large": {"h": 720, "w": 1280}, "medium": {"h": 480, "w": 854}, "small": {"h": 360, "w": 640}, "thumb": {"h": 150, "w": 150}},
			"video_info": {
				"variants": [
					{"bitrate": 2176000, "url": "https://video.twimg.com/ext_tw_video/123/pu/vid/1280x720/video.mp4"},
					{"bitrate": 832000, "url": "https://video.twimg.com/ext_tw_video/123/pu/vid/640x360/video.mp4"}
				]
			}
		}]
	}`

	mock := &mockGetter{
		response: &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(payload)),
		},
	}

	client := NewClient(mock, "")
	ext := NewExtractor(client)
	result, err := ext.Extract(context.Background(), "https://twitter.com/testuser/status/123456789", extract.ExtractOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Platform != "twitter" {
		t.Errorf("platform = %q, want twitter", result.Platform)
	}
	if !strings.Contains(result.Title, "Check out this video") {
		t.Errorf("title = %q, want to contain 'Check out this video'", result.Title)
	}
	if len(result.Media) == 0 {
		t.Fatal("expected at least one media item")
	}
	if result.Media[0].Type != "video" {
		t.Errorf("media type = %q, want video", result.Media[0].Type)
	}
	if len(result.Media[0].Sources) < 2 {
		t.Errorf("expected at least 2 sources, got %d", len(result.Media[0].Sources))
	}
}

func TestExtractPhotoTweet(t *testing.T) {
	payload := `{
		"__typename": "Tweet",
		"text": "Nice photo",
		"user": {"name": "Photo User", "screen_name": "photouser"},
		"favorite_count": 500,
		"retweet_count": 100,
		"reply_count": 10,
		"media_details": [{
			"type": "photo",
			"media_url_https": "https://pbs.twimg.com/media/photo.jpg",
			"original_info": {"height": 1080, "width": 1920},
			"sizes": {"large": {"h": 1080, "w": 1920}, "medium": {"h": 675, "w": 1200}, "small": {"h": 383, "w": 680}, "thumb": {"h": 150, "w": 150}},
			"video_info": {"variants": []}
		}]
	}`

	mock := &mockGetter{
		response: &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(payload)),
		},
	}

	client := NewClient(mock, "")
	ext := NewExtractor(client)
	result, err := ext.Extract(context.Background(), "https://x.com/photouser/status/999", extract.ExtractOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.Media) == 0 {
		t.Fatal("expected at least one media item")
	}
	if result.Media[0].Type != "image" {
		t.Errorf("media type = %q, want image", result.Media[0].Type)
	}
}

func TestExtractTombstone(t *testing.T) {
	payload := `{"__typename": "TweetTombstone", "text": "", "user": {}, "media_details": []}`

	mock := &mockGetter{
		response: &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(payload)),
		},
	}

	client := NewClient(mock, "")
	ext := NewExtractor(client)
	_, err := ext.Extract(context.Background(), "https://twitter.com/user/status/deleted123", extract.ExtractOptions{})
	if err == nil {
		t.Fatal("expected error for tombstone tweet")
	}
}

func TestExtractUpstreamError(t *testing.T) {
	mock := &mockGetter{
		response: &http.Response{
			StatusCode: 404,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader("not found")),
		},
	}

	client := NewClient(mock, "")
	ext := NewExtractor(client)
	_, err := ext.Extract(context.Background(), "https://twitter.com/user/status/404404", extract.ExtractOptions{})
	if err == nil {
		t.Fatal("expected error for 404 response")
	}
}

func TestDimensionsFromVariantURL(t *testing.T) {
	tests := []struct {
		url           string
		wantW, wantH int
	}{
		{"https://video.twimg.com/ext_tw_video/123/pu/vid/1280x720/video.mp4", 1280, 720},
		{"https://video.twimg.com/ext_tw_video/123/pu/vid/640x360/video.mp4", 640, 360},
		{"https://video.twimg.com/ext_tw_video/123/pu/pl/playlist.m3u8", 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			w, h := dimensionsFromVariantURL(tt.url)
			if w != tt.wantW || h != tt.wantH {
				t.Errorf("dimensionsFromVariantURL(%q) = (%d, %d), want (%d, %d)", tt.url, w, h, tt.wantW, tt.wantH)
			}
		})
	}
}

func TestQualityFromBitrate(t *testing.T) {
	tests := []struct {
		bitrate int
		want    string
	}{
		{0, "default"},
		{800000, "360p"},
		{1500000, "480p"},
		{3000000, "720p"},
		{6000000, "1080p"},
		{9000000, "1440p"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			if got := qualityFromBitrate(tt.bitrate); got != tt.want {
				t.Errorf("qualityFromBitrate(%d) = %q, want %q", tt.bitrate, got, tt.want)
			}
		})
	}
}
