package tiktok

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"fetchmoona/internal/extract"
)

type mockDoer struct {
	responses []*http.Response
	errors    []error
	calls     int
}

func (m *mockDoer) Do(req *http.Request) (*http.Response, error) {
	idx := m.calls
	m.calls++
	if idx >= len(m.responses) {
		return nil, io.ErrUnexpectedEOF
	}
	return m.responses[idx], m.errors[idx]
}

func newJSONResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestMatch(t *testing.T) {
	tests := []struct {
		url  string
		want bool
	}{
		{"https://www.tiktok.com/@user/video/123", true},
		{"https://vt.tiktok.com/ZSxQSEubN/", true},
		{"https://vm.tiktok.com/abc123/", true},
		{"https://m.tiktok.com/v/123", true},
		{"https://youtube.com/watch?v=abc", false},
		{"https://instagram.com/p/abc", false},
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

func TestIsShortLink(t *testing.T) {
	tests := []struct {
		url  string
		want bool
	}{
		{"https://vt.tiktok.com/ZSxQSEubN/", true},
		{"https://vm.tiktok.com/abc123/", true},
		{"https://www.tiktok.com/@user/video/123", false},
		{"https://youtube.com/watch?v=abc", false},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			if got := isShortLink(tt.url); got != tt.want {
				t.Errorf("isShortLink(%q) = %v, want %v", tt.url, got, tt.want)
			}
		})
	}
}

func TestExtractSuccess(t *testing.T) {
	payload := `{
		"code": 0,
		"msg": "success",
		"data": {
			"id": "7123456789",
			"title": "Test Video",
			"duration": 30,
			"play": "https://cdn.tiktok.com/play.mp4",
			"hdplay": "https://cdn.tiktok.com/hdplay.mp4",
			"play_count": 1000,
			"digg_count": 500,
			"comment_count": 50,
			"share_count": 25,
			"origin_cover": "https://cdn.tiktok.com/cover.jpg",
			"author": {
				"nickname": "TestUser",
				"unique_id": "testuser"
			}
		}
	}`

	mock := &mockDoer{
		responses: []*http.Response{
			newJSONResponse(200, payload),
			// Size probe HEAD returns 404 (no size)
			{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))},
		},
		errors: []error{nil, nil},
	}

	ext := NewExtractor(mock)
	result, err := ext.Extract(context.Background(), "https://www.tiktok.com/@testuser/video/7123456789", extract.ExtractOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Platform != "tiktok" {
		t.Errorf("platform = %q, want tiktok", result.Platform)
	}
	if result.Title != "Test Video" {
		t.Errorf("title = %q, want 'Test Video'", result.Title)
	}
	if len(result.Media) == 0 {
		t.Fatal("expected at least one media item")
	}
	if result.Media[0].Sources[0].URL != "https://cdn.tiktok.com/hdplay.mp4" {
		t.Errorf("source URL = %q, want hdplay URL", result.Media[0].Sources[0].URL)
	}
}

func TestExtractAPIError(t *testing.T) {
	payload := `{"code": -1, "msg": "video not found", "data": {}}`

	mock := &mockDoer{
		responses: []*http.Response{
			newJSONResponse(200, payload),
			// Retry attempt
			newJSONResponse(200, payload),
		},
		errors: []error{nil, nil},
	}

	ext := NewExtractor(mock)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := ext.Extract(ctx, "https://www.tiktok.com/@user/video/999", extract.ExtractOptions{})
	if err == nil {
		t.Fatal("expected error for code=-1 response")
	}
}

func TestExtractUpstreamHTTPError(t *testing.T) {
	mock := &mockDoer{
		responses: []*http.Response{
			newJSONResponse(503, "service unavailable"),
			// Retry
			newJSONResponse(503, "service unavailable"),
		},
		errors: []error{nil, nil},
	}

	ext := NewExtractor(mock)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := ext.Extract(ctx, "https://www.tiktok.com/@user/video/123", extract.ExtractOptions{})
	if err == nil {
		t.Fatal("expected error for 503 response")
	}
}

func TestExtractNoMedia(t *testing.T) {
	payload := `{"code": 0, "msg": "success", "data": {"id": "123", "title": "No Video", "play": "", "hdplay": ""}}`

	mock := &mockDoer{
		responses: []*http.Response{
			newJSONResponse(200, payload),
			// Retry
			newJSONResponse(200, payload),
		},
		errors: []error{nil, nil},
	}

	ext := NewExtractor(mock)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := ext.Extract(ctx, "https://www.tiktok.com/@user/video/123", extract.ExtractOptions{})
	if err == nil {
		t.Fatal("expected error when no media URL present")
	}
}
