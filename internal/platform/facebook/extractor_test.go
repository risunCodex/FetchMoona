package facebook

import "testing"

func TestMatchFacebookHosts(t *testing.T) {
	for _, rawURL := range []string{"https://www.facebook.com/watch?v=1", "https://fb.watch/abc"} {
		if !Match(rawURL) {
			t.Fatalf("expected match: %s", rawURL)
		}
	}
	if Match("https://example.com/watch") {
		t.Fatal("unexpected match")
	}
}

func TestFacebookMetadataHelpers(t *testing.T) {
	e := &Extractor{}
	html := `"name":"Alice","enable_reels_tab_deeplink":true "reaction_count":{"count":12 "comment_count":{"total_count":3 "share_count":{"count":2 "video_view_count":99 <meta property="og:title" content="99 views · Alice | Nice video">`
	m := e.extractMetadata(html, "https://facebook.com/reel/1")
	if m.Author != "Alice" || m.Views != 99 || m.Likes != 12 || m.Comments != 3 || m.Shares != 2 {
		t.Fatalf("metadata = %#v", m)
	}
}

func TestFacebookVideoFormatsDoNotIncludeThumbnails(t *testing.T) {
	e := &Extractor{}
	html := `"browser_native_hd_url":"https:\/\/video.fbcdn.net\/v\/a.mp4","preferred_thumbnail":{"uri":"https:\/\/scontent.fbcdn.net\/thumb.jpg"}`
	formats := e.extractFormatsForContent(html, "https://www.facebook.com/reel/123", fbContentReel)
	if len(formats) != 1 {
		t.Fatalf("formats len = %d, want 1", len(formats))
	}
	if formats[0].Type != "video" || formats[0].URL == "" {
		t.Fatalf("format = %#v", formats[0])
	}
}

func TestFacebookImageFormatsUseSubattachments(t *testing.T) {
	e := &Extractor{}
	html := `"all_subattachments":{"count":2,"nodes":[{"viewer_image":{"height":1080,"width":1080,"uri":"https:\/\/scontent.fbcdn.net\/t39.30808-6\/a_n.jpg?x=1"}},{"viewer_image":{"height":720,"width":720,"uri":"https:\/\/scontent.fbcdn.net\/t39.30808-6\/b_n.jpg?x=1"}}]}`
	formats := e.extractFormatsForContent(html, "https://www.facebook.com/example/posts/123", fbContentPost)
	if len(formats) != 2 {
		t.Fatalf("formats len = %d, want 2: %#v", len(formats), formats)
	}
	for _, format := range formats {
		if format.Type != "image" {
			t.Fatalf("format type = %q, want image", format.Type)
		}
	}
}
