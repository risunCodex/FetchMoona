package tiktok

import (
	"context"
	"net/http"
	"testing"

	"fetchmoona/internal/extract"
)

func TestMatch(t *testing.T) {
	if !Match("https://www.tiktok.com/@demo/video/123") {
		t.Fatal("expected tiktok match")
	}
	if Match("https://example.com/video/123") {
		t.Fatal("did not expect match")
	}
}

func TestExtractMapsTikWMResponse(t *testing.T) {
	extractor := NewExtractor(roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == "https://video.example.com/demo.mp4" {
			resp := bodyResponse(200, "x")
			resp.Header.Set("Content-Length", "1234")
			return resp, nil
		}
		return bodyResponse(200, `{"code":0,"data":{"id":"123","title":"Demo","duration":12,"hdplay":"https://video.example.com/demo.mp4","play_count":10,"digg_count":2,"comment_count":1,"share_count":3,"origin_cover":"https://image.example.com/cover.jpg","author":{"nickname":"Creator","unique_id":"creator1"}}}`), nil
	}))
	result, err := extractor.Extract(context.Background(), "https://www.tiktok.com/@demo/video/123", extract.ExtractOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Platform != "tiktok" || result.ExtractProfile != "native" {
		t.Fatalf("result = %#v", result)
	}
	if len(result.Media) != 1 || result.Media[0].Type != "video" {
		t.Fatalf("media = %#v", result.Media)
	}
	if result.Media[0].Sources[0].URL == "" {
		t.Fatal("expected video url")
	}
	if result.Media[0].Sources[0].FileSizeBytes != 1234 {
		t.Fatalf("file size = %d, want 1234", result.Media[0].Sources[0].FileSizeBytes)
	}
}
