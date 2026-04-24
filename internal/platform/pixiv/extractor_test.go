package pixiv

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
	if !Match("https://www.pixiv.net/en/artworks/123456") {
		t.Fatal("expected pixiv match")
	}
}

func TestExtractArtworkID(t *testing.T) {
	if got := extractArtworkID("https://www.pixiv.net/en/artworks/123456"); got != "123456" {
		t.Fatalf("got %q", got)
	}
}

func TestExtractMapsPayload(t *testing.T) {
	extractor := NewExtractor(probe.GetterFunc(func(ctx context.Context, rawURL string, headers map[string]string) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"error":false,"body":{"illustTitle":"Demo","userName":"Artist","userAccount":"artist","viewCount":10,"likeCount":5,"bookmarkCount":3,"commentCount":1,"pageCount":1,"urls":{"original":"https://i.pximg.net/img-original/img/2024/01/01/00/00/00/123456_p0.jpg"}}}`))}, nil
	}))
	result, err := extractor.Extract(context.Background(), "https://www.pixiv.net/en/artworks/123456", extract.ExtractOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Platform != "pixiv" || len(result.Media) != 1 {
		t.Fatalf("result = %#v", result)
	}
	if result.Media[0].Type != "image" {
		t.Fatalf("media = %#v", result.Media)
	}
}
