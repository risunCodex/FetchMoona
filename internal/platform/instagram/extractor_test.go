package instagram

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/platform/probe"
)

func TestMatch(t *testing.T) {
	if !Match("https://www.instagram.com/p/ABC123/") {
		t.Fatal("expected instagram match")
	}
	if Match("https://example.com/p/ABC123/") {
		t.Fatal("did not expect match")
	}
}

func TestExtractShortcode(t *testing.T) {
	if got := extractShortcode("https://www.instagram.com/reel/ABC123/"); got != "ABC123" {
		t.Fatalf("got %q", got)
	}
}

func TestExtractMapsPayload(t *testing.T) {
	extractor := NewExtractor(probe.GetterFunc(func(ctx context.Context, rawURL string, headers map[string]string) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":{"xdt_shortcode_media":{"id":"1","__typename":"GraphVideo","display_url":"https://image.example.com/cover.jpg","video_url":"https://video.example.com/demo.mp4","is_video":true,"video_view_count":99,"edge_media_preview_like":{"count":5},"edge_media_to_comment":{"count":2},"owner":{"username":"demo","full_name":"Demo"}}}}`))}, nil
	}))
	result, err := extractor.Extract(context.Background(), "https://www.instagram.com/reel/ABC123/", extract.ExtractOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Platform != "instagram" || len(result.Media) != 1 {
		t.Fatalf("result = %#v", result)
	}
	if result.Media[0].Sources[0].URL != "https://video.example.com/demo.mp4" {
		t.Fatalf("sources = %#v", result.Media[0].Sources)
	}
}
