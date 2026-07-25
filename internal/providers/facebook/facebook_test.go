package facebook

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
		{"https://www.facebook.com/watch/?v=12345", true},
		{"https://fb.watch/abc123/", true},
		{"https://fb.com/video/123", true},
		{"https://www.facebook.com/johndoe/posts/12345", true},
		{"https://www.facebook.com/reel/12345", true},
		// non-Facebook
		{"https://instagram.com/p/test/", false},
		{"https://tiktok.com/@user/video/123", false},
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

func TestDetectAccessIssue(t *testing.T) {
	tests := []struct {
		html string
		want accessIssue
	}{
		{
			html: `<div>playable_url: "test.mp4"</div><div>og:video: "test.mp4"</div>`,
			want: accessOK,
		},
		{
			html: `You must log in to continue. <form action="/login.php">`,
			want: accessLoginRequired,
		},
		{
			html: "This content is age-restricted and requires you to confirm your age",
			want: accessAgeGate,
		},
		{
			html: "This video may show sensitive content. Would you like to continue?",
			want: accessSensitive,
		},
		{
			html: "This content isn't available right now",
			want: accessUnavailable,
		},
		{
			html: "This page isn't available",
			want: accessUnavailable,
		},
		// Login wall with media → still OK (media may be public)
		{
			html: `You must log in to continue.<div>playable_url: "test.mp4"</div>`,
			want: accessOK,
		},
	}
	for _, tt := range tests {
		got := detectAccessIssue(tt.html)
		if got != tt.want {
			t.Errorf("detectAccessIssue(html) = %d, want %d", got, tt.want)
		}
	}
}

func TestParsePublicVideo(t *testing.T) {
	data, err := os.ReadFile("testdata/public_video.html")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	result, err := parse(string(data), "https://www.facebook.com/watch/?v=123456789")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	if result.Platform != "facebook" {
		t.Errorf("platform = %q, want facebook", result.Platform)
	}
	if result.ContentType != "video" {
		t.Errorf("contentType = %q, want video", result.ContentType)
	}
	if result.Author == "" {
		t.Error("author is empty")
	}
	if len(result.Media) == 0 {
		t.Fatal("expected at least one media item")
	}
	// Should have video URLs
	foundVideo := false
	for _, m := range result.Media {
		if m.Ext == "mp4" {
			foundVideo = true
			break
		}
	}
	if !foundVideo {
		t.Error("no mp4 media found in parse output")
	}
}

func TestParseLoginWallNoMedia(t *testing.T) {
	data, err := os.ReadFile("testdata/login_wall.html")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	issue := detectAccessIssue(string(data))
	if issue != accessLoginRequired {
		t.Errorf("detectAccessIssue(login_wall) = %d, want %d (accessLoginRequired)", issue, accessLoginRequired)
	}
	if !issue.isRetryableWithCookie() {
		t.Error("login wall should be retryable with cookie")
	}
}

func TestParseAgeGate(t *testing.T) {
	data, err := os.ReadFile("testdata/age_gate.html")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}

	issue := detectAccessIssue(string(data))
	if issue != accessAgeGate {
		t.Errorf("detectAccessIssue(age_gate) = %d, want %d (accessAgeGate)", issue, accessAgeGate)
	}
	if !issue.isRetryableWithCookie() {
		t.Error("age gate should be retryable with cookie")
	}
}

func TestParseNoMedia(t *testing.T) {
	// Parse HTML with no recognizable media
	result, err := parse(`<html><head><meta property="og:title" content="No Media Page"></head><body></body></html>`, "https://www.facebook.com/photo/?fbid=123")
	if err == nil {
		t.Errorf("expected error for no-media page, got result %+v", result)
	} else {
		got := err.Error()
		if got != "no media found" && !strings.Contains(got, "no_media") {
			t.Errorf("error = %q, want 'no media found'", got)
		}
	}
}

func TestAccessRetryableClassification(t *testing.T) {
	tests := []struct {
		issue    accessIssue
		retryable bool
	}{
		{accessOK, false},
		{accessLoginRequired, true},
		{accessAgeGate, true},
		{accessSensitive, true},
		{accessUnavailable, false},
	}
	for _, tt := range tests {
		got := tt.issue.isRetryableWithCookie()
		if got != tt.retryable {
			t.Errorf("issue %d isRetryableWithCookie = %v, want %v", tt.issue, got, tt.retryable)
		}
	}
}

func TestPlatform(t *testing.T) {
	ext := NewExtractor(nil, nil)
	if ext.Platform() != "facebook" {
		t.Errorf("Platform() = %q, want facebook", ext.Platform())
	}
}

func TestContentType(t *testing.T) {
	tests := []struct {
		url  string
		want string
	}{
		{"https://www.facebook.com/reel/12345", "reel"},
		{"https://www.facebook.com/share/r/abc123/", "reel"},
		{"https://www.facebook.com/watch/?v=12345", "video"},
		{"https://www.facebook.com/share/v/abc/", "video"},
		{"https://www.facebook.com/photo/?fbid=123", "image"},
		{"https://www.facebook.com/stories/12345", "story"},
		{"https://www.facebook.com/user/posts/123", "post"},
	}
	for _, tt := range tests {
		got := contentType(tt.url)
		if got != tt.want {
			t.Errorf("contentType(%q) = %q, want %q", tt.url, got, tt.want)
		}
	}
}

func TestCanonicalSourceURL(t *testing.T) {
	got := canonicalSourceURL("https://www.facebook.com/johndoe/videos/12345/", "https://fb.watch/abc123/")
	if !strings.Contains(got, "facebook.com") {
		t.Errorf("canonicalSourceURL = %q, expected facebook.com URL", got)
	}
}
