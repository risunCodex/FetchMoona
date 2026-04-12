package facebook

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestMatch(t *testing.T) {
	if !Match("https://www.facebook.com/reel/123") {
		t.Fatal("expected facebook match")
	}
}

func TestExtractMetadataFallbackStatsFromTitleAndCleanup(t *testing.T) {
	e := NewExtractor(nil)
	html := `<html><head><meta property="og:title" content="83K views · 1.3K reactions | A very cool clip | Jane Doe"></head><body><script>"name":"Jane Doe","enable_reels_tab_deeplink":true</script></body></html>`
	m := e.extractMetadata(html, "https://facebook.com/reel/123")
	if m.Views != 83000 || m.Likes != 1300 || m.Title != "A very cool clip" {
		t.Fatalf("meta = %#v", m)
	}
}

func TestExtractFormatsProgressiveStoryURLs(t *testing.T) {
	e := NewExtractor(nil)
	html := `"progressive_url":"https:\/\/video.cdn.test\/story_hd.mp4?_nc_cat=1","failure_reason":null,"metadata":{"quality":"HD"}`
	formats := e.extractFormats(html)
	if len(formats) == 0 || formats[0].Quality != "HD" || formats[0].URL != "https://video.cdn.test/story_hd.mp4?_nc_cat=1" {
		t.Fatalf("formats = %#v", formats)
	}
}

func TestPreferStoryFormatsPicksHighestQuality(t *testing.T) {
	got := preferStoryFormats([]rawFormat{{Quality: "SD", URL: "https://video.cdn.test/story_sd.mp4"}, {Quality: "HD", URL: "https://video.cdn.test/story_hd.mp4"}})
	if len(got) != 1 || got[0].Quality != "HD" {
		t.Fatalf("got = %#v", got)
	}
}

func TestCheckLoginRequiredDoesNotFailWhenMediaPresent(t *testing.T) {
	e := NewExtractor(nil)
	html := `<html><body>login.php "progressive_url":"https:\/\/video.cdn.test\/story_sd.mp4"</body></html>`
	if err := e.checkLoginRequired(html); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
}

func TestCleanFacebookTitle(t *testing.T) {
	if got := cleanFacebookTitle("My title|John Doe", "John Doe"); !strings.Contains(got, "My title") {
		t.Fatalf("got %q", got)
	}
}

func TestBuildMediaItemsCreatesMultipleImageItemsForGallery(t *testing.T) {
	formats := []rawFormat{
		{Quality: "Original", URL: "https://image.example.com/1.jpg"},
		{Quality: "Original", URL: "https://image.example.com/2.jpg"},
		{Quality: "Original", URL: "https://image.example.com/3.jpg"},
	}
	items := buildMediaItems(context.Background(), nil, formats, fbMetadata{Thumbnail: "https://image.example.com/thumb.jpg"}, "https://www.facebook.com/post/123")
	if len(items) != 3 {
		t.Fatalf("len(items) = %d, want 3", len(items))
	}
	if items[0].Type != "image" || items[1].Type != "image" || items[2].Type != "image" {
		t.Fatalf("items = %#v", items)
	}
	gotURLs := []string{items[0].Sources[0].URL, items[1].Sources[0].URL, items[2].Sources[0].URL}
	wantURLs := []string{"https://image.example.com/1.jpg", "https://image.example.com/2.jpg", "https://image.example.com/3.jpg"}
	if !reflect.DeepEqual(gotURLs, wantURLs) {
		t.Fatalf("urls = %#v, want %#v", gotURLs, wantURLs)
	}
}
