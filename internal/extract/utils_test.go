package extract

import "testing"

func TestNormalizeContentType(t *testing.T) {
	if got := NormalizeContentType("video/mp4; charset=utf-8", "audio/mpeg"); got != "video/mp4" {
		t.Fatalf("NormalizeContentType(primary) = %q, want %q", got, "video/mp4")
	}
	if got := NormalizeContentType("", "audio/mpeg"); got != "audio/mpeg" {
		t.Fatalf("NormalizeContentType(fallback) = %q, want %q", got, "audio/mpeg")
	}
}

func TestMIMETypeFromFormat(t *testing.T) {
	tests := map[string]string{
		"mp3":  "audio/mpeg",
		".m4a": "audio/mp4",
		"ogg":  "audio/ogg",
		"flac": "audio/flac",
		"wav":  "audio/wav",
		"mkv":  "video/x-matroska",
		"jpg":  "image/jpeg",
	}
	for input, want := range tests {
		if got := MIMETypeFromFormat(input); got != want {
			t.Fatalf("MIMETypeFromFormat(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestHasKnownMediaExtension(t *testing.T) {
	if !HasKnownMediaExtension("clip.mp4") {
		t.Fatal("HasKnownMediaExtension(mp4) = false, want true")
	}
	if HasKnownMediaExtension("clip.unknown") {
		t.Fatal("HasKnownMediaExtension(unknown) = true, want false")
	}
}
