package instagram

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"fetchmoona/internal/downloader"
)

func TestCanHandle(t *testing.T) {
	tests := []struct {
		url  string
		want bool
	}{
		{"https://www.instagram.com/p/ABC123xyz/", true},
		{"https://instagram.com/reel/ABC123xyz/?utm=src", true},
		{"https://www.instagr.am/tv/ABC123/", true},
		{"https://instagram.com/user/p/ABC-123_x/", true},
		// non-Instagram URLs
		{"https://www.facebook.com/video/123", false},
		{"https://tiktok.com/@user/video/123", false},
		{"https://twitter.com/user/status/123", false},
		{"", false},
		{"https://instagram.com/explore/tags/cats/", false},
		{"https://instagram.com/stories/user/123/", false},
	}
	for _, tt := range tests {
		ext := NewExtractor(nil, nil)
		got := ext.CanHandle(tt.url)
		if got != tt.want {
			t.Errorf("CanHandle(%q) = %v, want %v", tt.url, got, tt.want)
		}
	}
}

func TestParseGraphQLMediaVideo(t *testing.T) {
	data, err := os.ReadFile("testdata/graphql_video.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var m graphQLMedia
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}

	result := parseGraphQLMedia(m)

	if result.Platform != "instagram" {
		t.Errorf("platform = %q, want instagram", result.Platform)
	}
	if result.PostID != "ABC123xyz" {
		t.Errorf("postID = %q, want ABC123xyz", result.PostID)
	}
	if result.Author != "test_user" {
		t.Errorf("author = %q, want test_user", result.Author)
	}
	if !strings.Contains(result.Title, "Hello World") {
		t.Errorf("title = %q, want contains 'Hello World'", result.Title)
	}
	if result.ContentType != "video" {
		t.Errorf("contentType = %q, want video", result.ContentType)
	}
	if len(result.Media) != 1 {
		t.Fatalf("media count = %d, want 1", len(result.Media))
	}
	if result.Media[0].Ext != "mp4" {
		t.Errorf("media ext = %q, want mp4", result.Media[0].Ext)
	}
	if result.Media[0].URL == "" {
		t.Error("media URL is empty")
	}
	if result.Thumbnail == "" {
		t.Error("thumbnail is empty")
	}
	if result.Engagement.Views == nil || *result.Engagement.Views != 50000 {
		t.Errorf("views = %v, want 50000", result.Engagement.Views)
	}
	if result.Engagement.Likes == nil || *result.Engagement.Likes != 1200 {
		t.Errorf("likes = %v, want 1200", result.Engagement.Likes)
	}
	if result.Engagement.Comments == nil || *result.Engagement.Comments != 85 {
		t.Errorf("comments = %v, want 85", result.Engagement.Comments)
	}
}

func TestParseGraphQLMediaSidecar(t *testing.T) {
	data, err := os.ReadFile("testdata/graphql_sidecar.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var m graphQLMedia
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}

	result := parseGraphQLMedia(m)

	if result.ContentType != "carousel" {
		t.Errorf("contentType = %q, want carousel", result.ContentType)
	}
	if len(result.Media) != 2 {
		t.Fatalf("media count = %d, want 2", len(result.Media))
	}
	// First item: image
	if result.Media[0].Ext != "jpg" {
		t.Errorf("media[0] ext = %q, want jpg", result.Media[0].Ext)
	}
	// Second item: video
	if result.Media[1].Ext != "mp4" {
		t.Errorf("media[1] ext = %q, want mp4", result.Media[1].Ext)
	}
}

func TestClassifyMessage(t *testing.T) {
	tests := []struct {
		msg  string
		kind downloader.ErrorKind
	}{
		{"login_required", downloader.KindAuthRequired},
		{"user is not logged in", downloader.KindAuthRequired},
		{"You must be logged in to view this page", downloader.KindAuthRequired},
		{"media not found", downloader.KindNoMedia},
		{"does not exist", downloader.KindNoMedia},
		{"rate limited", downloader.KindAuthRequired},
	}
	for _, tt := range tests {
		err := classifyMessage(tt.msg)
		if err == nil {
			t.Errorf("classifyMessage(%q) returned nil", tt.msg)
			continue
		}
		// classifyMessage returns *downloader.ExtractError via typed helpers
		got := err.Error()
		switch tt.kind {
		case downloader.KindAuthRequired:
			if !strings.Contains(got, "auth_required") && !strings.Contains(got, "authentication required") {
				t.Errorf("classifyMessage(%q) = %q, want auth_required error", tt.msg, got)
			}
		case downloader.KindNoMedia:
			if !strings.Contains(got, "no_media") && !strings.Contains(got, "no media found") {
				t.Errorf("classifyMessage(%q) = %q, want no_media error", tt.msg, got)
			}
		}
	}
}

func TestPlatform(t *testing.T) {
	ext := NewExtractor(nil, nil)
	if ext.Platform() != "instagram" {
		t.Errorf("Platform() = %q, want instagram", ext.Platform())
	}
}

func TestShortcodeToMediaID(t *testing.T) {
	id, err := shortcodeToMediaID("B")
	if err != nil {
		t.Fatal(err)
	}
	if id == "" {
		t.Error("expected non-empty media ID")
	}
}

func TestExtractCSRFToken(t *testing.T) {
	token := extractCSRFToken("sessionid=abc; csrftoken=xyz123; rur=def")
	if token != "xyz123" {
		t.Errorf("csrftoken = %q, want xyz123", token)
	}

	empty := extractCSRFToken("sessionid=abc; rur=def")
	if empty != "" {
		t.Errorf("expected empty, got %q", empty)
	}
}


