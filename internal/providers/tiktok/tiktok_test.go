package tiktok

import (
	"os"
	"strings"
	"testing"
)

func TestCanHandle(t *testing.T) {
	tests := []struct {
		url  string
		want bool
	}{
		{"https://www.tiktok.com/@user/video/12345", true},
		{"https://tiktok.com/@user/video/12345?is_copy_url=1", true},
		{"https://vm.tiktok.com/abc123/", true},
		// non-TikTok
		{"https://instagram.com/p/test/", false},
		{"https://www.facebook.com/video/123", false},
		{"https://twitter.com/user/status/123", false},
		{"", false},
	}
	for _, tt := range tests {
		ext := NewExtractor(nil, nil)
		got := ext.CanHandle(tt.url)
		if got != tt.want {
			t.Errorf("CanHandle(%q) = %v, want %v", tt.url, got, tt.want)
		}
	}
}

func TestParseTikwmVideo(t *testing.T) {
	data, err := os.ReadFile("testdata/video.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	result, err := parseTikwm(string(data))
	if err != nil {
		t.Fatalf("parseTikwm: %v", err)
	}

	if result.Platform != "tiktok" {
		t.Errorf("platform = %q, want tiktok", result.Platform)
	}
	if result.ContentType != "video" {
		t.Errorf("contentType = %q, want video", result.ContentType)
	}
	if result.Author != "test_creator" {
		t.Errorf("author = %q, want test_creator", result.Author)
	}
	if result.Title != "My TikTok Video" {
		t.Errorf("title = %q, want 'My TikTok Video'", result.Title)
	}
	if result.Thumbnail == "" {
		t.Error("thumbnail is empty")
	}
	if len(result.Media) < 2 {
		t.Errorf("media count = %d, want >= 2 (hd+sd or more)", len(result.Media))
	}
	if result.Engagement.Views == nil || *result.Engagement.Views != 100000 {
		t.Errorf("views = %v, want 100000", result.Engagement.Views)
	}
	if result.Engagement.Likes == nil || *result.Engagement.Likes != 5000 {
		t.Errorf("likes = %v, want 5000", result.Engagement.Likes)
	}
	if result.Engagement.Comments == nil || *result.Engagement.Comments != 300 {
		t.Errorf("comments = %v, want 300", result.Engagement.Comments)
	}
}

func TestParseTikwmSlideshow(t *testing.T) {
	data, err := os.ReadFile("testdata/slideshow.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	result, err := parseTikwm(string(data))
	if err != nil {
		t.Fatalf("parseTikwm: %v", err)
	}

	if result.ContentType != "carousel" {
		t.Errorf("contentType = %q, want carousel", result.ContentType)
	}
	if len(result.Media) != 3 {
		t.Errorf("media count = %d, want 3", len(result.Media))
	}
	for i, m := range result.Media {
		if m.Ext != "jpg" {
			t.Errorf("media[%d] ext = %q, want jpg", i, m.Ext)
		}
	}
}

func TestParseTikwmNoMedia(t *testing.T) {
	data, err := os.ReadFile("testdata/no_media.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	_, err = parseTikwm(string(data))
	if err == nil {
		t.Error("expected error for no-media response")
	}
	got := err.Error()
	if got != "no media found" && !strings.Contains(got, "no_media") {
		t.Errorf("error = %q, want 'no media found'", got)
	}
}

func TestPlatform(t *testing.T) {
	ext := NewExtractor(nil, nil)
	if ext.Platform() != "tiktok" {
		t.Errorf("Platform() = %q, want tiktok", ext.Platform())
	}
}

func TestIsHTTPURL(t *testing.T) {
	tests := []struct {
		url  string
		want bool
	}{
		{"https://cdn.example.com/video.mp4", true},
		{"http://cdn.example.com/video.mp4", true},
		{"ftp://cdn.example.com/video.mp4", false},
		{"//cdn.example.com/video.mp4", false},
		{"", false},
	}
	for _, tt := range tests {
		got := isHTTPURL(tt.url)
		if got != tt.want {
			t.Errorf("isHTTPURL(%q) = %v, want %v", tt.url, got, tt.want)
		}
	}
}
