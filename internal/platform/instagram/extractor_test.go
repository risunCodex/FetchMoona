package instagram

import (
	"context"
	"testing"

	"fetchmoona/internal/extract"
)

func TestShortcodeToMediaID(t *testing.T) {
	got, err := shortcodeToMediaID("A")
	if err != nil {
		t.Fatal(err)
	}
	if got != "0" {
		t.Fatalf("media id = %q, want 0", got)
	}
	got, err = shortcodeToMediaID("BA")
	if err != nil {
		t.Fatal(err)
	}
	if got != "64" {
		t.Fatalf("media id = %q, want 64", got)
	}
}

func TestBestDisplayURLUsesLargestResource(t *testing.T) {
	url, width, height := bestDisplayURL("small.jpg", []displayResource{
		{Src: "medium.jpg", Width: 640, Height: 640},
		{Src: "large.jpg", Width: 1080, Height: 1080},
	}, 320, 320)
	if url != "large.jpg" || width != 1080 || height != 1080 {
		t.Fatalf("best = %q %dx%d", url, width, height)
	}
}

func TestParseGraphQLSkipsEmptyVideoURL(t *testing.T) {
	var media graphQLMedia
	media.ID = "1"
	media.IsVideo = true
	media.DisplayURL = "thumb.jpg"
	media.Owner.Username = "alice"
	parsed := parseGraphQLMedia("https://www.instagram.com/reel/ABC/", media)
	if len(parsed.items) != 0 {
		t.Fatalf("items = %#v, want empty", parsed.items)
	}
}

func TestStoryRequiresCookie(t *testing.T) {
	e := NewExtractor(nil)
	_, err := e.Extract(context.Background(), "https://www.instagram.com/stories/alice/123", extract.ExtractOptions{})
	if err == nil {
		t.Fatal("expected auth error")
	}
	if appErr := extract.AsAppError(err); appErr == nil || appErr.Kind != extract.KindAuthRequired {
		t.Fatalf("err = %#v", err)
	}
}
