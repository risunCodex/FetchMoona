package threads

import "testing"

func TestIsThreadsURL(t *testing.T) {
	if !isThreadsURL("https://www.threads.net/@user/post/ABC123") {
		t.Fatal("expected threads match")
	}
	if !isThreadsURL("https://threads.com/@user/post/ABC123") {
		t.Fatal("expected threads.com match")
	}
	if isThreadsURL("https://www.instagram.com/reel/ABC123/") {
		t.Fatal("did not expect instagram match")
	}
}

func TestNormalizeThreadsURL(t *testing.T) {
	normalized, err := normalizeThreadsURL("https://threads.com/@user/post/ABC123")
	if err != nil || normalized != "https://www.threads.net/@user/post/ABC123" {
		t.Fatalf("normalized = %q err=%v", normalized, err)
	}
}

func TestThreadsHTMLParsing(t *testing.T) {
	html := []byte(`<html><head><meta property="og:title" content="Sample Threads Post" /><meta content="Example description" property="og:description" /><meta property="og:image" content="https://scontent.cdninstagram.com/v/t51.2885-15/12345_n.jpg" /></head><body><button aria-label="Suka"><span>60</span></button><button aria-label="Komentar"><span>12</span></button><button aria-label="Bagikan"><span>3</span></button><video src="https://scontent.cdninstagram.com/v/t50.2886-16/12345_n.mp4?stp=dst-mp4"></video><script>{"video":"https:\/\/scontent.cdninstagram.com\/v\/t50.2886-16\/99999_n.mp4?stp=dst-mp4","image":"https:\/\/scontent.cdninstagram.com\/v\/t51.2885-15\/77777_n.webp"}</script></body></html>`)
	meta := parseMetaProperties(html)
	if meta["og:title"] != "Sample Threads Post" {
		t.Fatalf("meta = %#v", meta)
	}
	videos, images := collectMediaURLs(html, meta)
	if len(videos) == 0 || len(images) != 0 {
		t.Fatalf("videos=%v images=%v", videos, images)
	}
	likes, comments, shares, _ := parseEngagement(html)
	if likes != 60 || comments != 12 || shares != 3 {
		t.Fatalf("engagement mismatch")
	}
}
