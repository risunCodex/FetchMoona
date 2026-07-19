package downloader

import "testing"

func TestCleanOriginURLStripsNestedShareTracking(t *testing.T) {
	raw := "https://www.facebook.com/reel/1365347314980067/?rdid=Zw6IrrZadcB2j6pV&share_url=https%3A%2F%2Fwww.facebook.com%2Fshare%2Fr%2F1cKquFaUa8%2F"
	got := CleanOriginURL(raw)
	want := "https://www.facebook.com/reel/1365347314980067/"
	if got != want {
		t.Fatalf("CleanOriginURL() = %q, want %q", got, want)
	}
}

func TestCleanOriginURLKeepsMeaningfulQuery(t *testing.T) {
	raw := "https://www.facebook.com/photo/?fbid=123&set=a.456&fbclid=abc"
	got := CleanOriginURL(raw)
	if got != "https://www.facebook.com/photo/?fbid=123&set=a.456" {
		t.Fatalf("CleanOriginURL() = %q, want meaningful query retained", got)
	}
}
