package twitter

import (
	"os"
	"testing"
)

func TestCanHandle(t *testing.T) {
	tests := []struct {
		url  string
		want bool
	}{
		{"https://twitter.com/user/status/1234567890", true},
		{"https://x.com/user/status/1234567890", true},
		{"https://x.com/user/status/1234567890/photo/1", true},
		{"https://twitter.com/elonmusk/status/1234567890?utm=src", true},
		// non-Twitter
		{"https://instagram.com/p/test/", false},
		{"https://www.facebook.com/video/123", false},
		{"https://tiktok.com/@user/video/123", false},
		{"https://twitter.com/user", false},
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

func TestParseGraphQLVideo(t *testing.T) {
	data, err := os.ReadFile("testdata/graphql_video.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	result, err := parseGraphQL(string(data))
	if err != nil {
		t.Fatalf("parseGraphQL: %v", err)
	}

	if result.Platform != "twitter" {
		t.Errorf("platform = %q, want twitter", result.Platform)
	}
	if result.ContentType != "video" {
		t.Errorf("contentType = %q, want video", result.ContentType)
	}
	if result.Author != "twitter_user" {
		t.Errorf("author = %q, want twitter_user", result.Author)
	}
	if result.Title == "" {
		t.Error("title is empty")
	}
	if len(result.Media) == 0 {
		t.Fatal("expected at least one media item")
	}
	// Video variants should be sorted by bitrate desc
	for _, m := range result.Media {
		if m.Ext != "mp4" {
			t.Errorf("media ext = %q, want mp4", m.Ext)
		}
		if m.URL == "" {
			t.Error("media URL is empty")
		}
	}
	if result.Engagement.Views == nil || *result.Engagement.Views != 150000 {
		t.Errorf("views = %v, want 150000", result.Engagement.Views)
	}
	if result.Engagement.Likes == nil || *result.Engagement.Likes != 5000 {
		t.Errorf("likes = %v, want 5000", result.Engagement.Likes)
	}
}

func TestParseFxTwitterPhoto(t *testing.T) {
	data, err := os.ReadFile("testdata/fxtwitter_photo.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	result, err := parseFxTwitter(string(data))
	if err != nil {
		t.Fatalf("parseFxTwitter: %v", err)
	}

	if result.ContentType != "image" {
		t.Errorf("contentType = %q, want image", result.ContentType)
	}
	if result.Author != "Photo User" {
		t.Errorf("author = %q, want 'Photo User'", result.Author)
	}
	if result.AuthorID != "555555" {
		t.Errorf("authorID = %q, want 555555", result.AuthorID)
	}
	if len(result.Media) != 2 {
		t.Errorf("media count = %d, want 2", len(result.Media))
	}
	for _, m := range result.Media {
		if m.Ext != "jpg" {
			t.Errorf("media ext = %q, want jpg", m.Ext)
		}
	}
	if result.Engagement.Likes == nil || *result.Engagement.Likes != 4200 {
		t.Errorf("likes = %v, want 4200", result.Engagement.Likes)
	}
	if result.Engagement.Views == nil || *result.Engagement.Views != 95000 {
		t.Errorf("views = %v, want 95000", result.Engagement.Views)
	}
	if result.Title != "Beautiful sunset photo 🌅" {
		t.Errorf("title = %q, want 'Beautiful sunset photo 🌅'", result.Title)
	}
}

func TestParseGraphQLNoMedia(t *testing.T) {
	data, err := os.ReadFile("testdata/not_found.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	_, err = parseGraphQL(string(data))
	if err == nil {
		t.Error("expected error for no-media response")
	}
}

func TestPlatform(t *testing.T) {
	ext := NewExtractor(nil, nil)
	if ext.Platform() != "twitter" {
		t.Errorf("Platform() = %q, want twitter", ext.Platform())
	}
}

func TestEnvOr(t *testing.T) {
	got := envOr("UNLIKELY_SET_ENV_VAR_TEST", "default_value")
	if got != "default_value" {
		t.Errorf("envOr = %q, want default_value", got)
	}
}
