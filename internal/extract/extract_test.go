package extract

import (
	"strings"
	"testing"
)

func TestFinalizeResultAddsFilename(t *testing.T) {
	result, err := finalizeResult(&Result{
		Platform:    "youtube",
		SourceURL:   "https://www.youtube.com/watch?v=0OeML2iUeF4",
		Title:       " (ask eternity Remix)",
		Author:      Author{Name: "hehehe"},
		ContentType: "post",
		Media:       []MediaItem{{Type: "video", Sources: []MediaSource{{Container: "mp4", URL: "https://example.com/video.mp4"}}}},
	}, "https://www.youtube.com/watch?v=0OeML2iUeF4", "youtube", "native")
	if err != nil {
		t.Fatal(err)
	}
	if result.Filename == "" {
		t.Fatalf("filename missing: %#v", result)
	}
	if got, want := result.Filename[len(result.Filename)-4:], ".mp4"; got != want {
		t.Fatalf("filename extension = %q, want %q", got, want)
	}
	if len(result.Filename) < 15 || result.Filename[len(result.Filename)-15:len(result.Filename)-4] != "_[DownAria]" {
		t.Fatalf("filename = %q, want branded suffix", result.Filename)
	}
	if result.ContentType != "video" {
		t.Fatalf("content type = %q, want video", result.ContentType)
	}
	if result.ExtractProfile == "" {
		t.Fatal("expected extract profile")
	}
	if result.Media[0].Filename != result.Filename {
		t.Fatalf("media filename = %q, want %q", result.Media[0].Filename, result.Filename)
	}
}

func TestFinalizeResultAddsIndexedMediaFilenamesForGallery(t *testing.T) {
	result, err := finalizeResult(&Result{
		Platform:    "facebook",
		SourceURL:   "https://www.facebook.com/post/123",
		Title:       "Gallery",
		Author:      Author{Name: "Author"},
		ContentType: "post",
		Media: []MediaItem{
			{Type: "image", Sources: []MediaSource{{Container: "jpg", URL: "https://example.com/1.jpg"}}},
			{Type: "image", Sources: []MediaSource{{Container: "jpg", URL: "https://example.com/2.jpg"}}},
		},
	}, "https://www.facebook.com/post/123", "facebook", "native")
	if err != nil {
		t.Fatal(err)
	}
	if result.Media[0].Filename == "" || result.Media[1].Filename == "" {
		t.Fatalf("media filenames missing: %#v", result.Media)
	}
	if !strings.Contains(result.Media[0].Filename, "_01.") || !strings.Contains(result.Media[1].Filename, "_02.") {
		t.Fatalf("unexpected media filenames: %#v", result.Media)
	}
}

func TestInferExtensionPrefersVideoOverImage(t *testing.T) {
	result := &Result{ContentType: "post", Media: []MediaItem{
		{Type: "image", Sources: []MediaSource{{Container: "jpg", URL: "https://example.com/cover.jpg"}}},
		{Type: "video", Sources: []MediaSource{{Container: "mp4", URL: "https://example.com/video.mp4"}}},
	}}
	if got := inferExtension(result); got != "mp4" {
		t.Fatalf("inferExtension() = %q, want mp4", got)
	}
}

func TestApplyVisibilityUsesCookieAuthAsPrivate(t *testing.T) {
	result := &Result{Visibility: "public"}
	applyVisibility(result, ExtractOptions{UseAuth: true, CookieHeader: "sid=1"})
	if result.Visibility != "private" {
		t.Fatalf("visibility = %q, want private", result.Visibility)
	}
}

func TestApplyVisibilityDefaultsUnknownToPublic(t *testing.T) {
	result := &Result{Visibility: "unknown"}
	applyVisibility(result, ExtractOptions{})
	if result.Visibility != "public" {
		t.Fatalf("visibility = %q, want public", result.Visibility)
	}
}

func TestNormalizeFileSizesDropsBogusTinyValues(t *testing.T) {
	result := &Result{FileSizeBytes: 1, Media: []MediaItem{{FileSizeBytes: 1, Sources: []MediaSource{{URL: "https://example.com/a.jpg", FileSizeBytes: 1}, {URL: "https://example.com/b.jpg", FileSizeBytes: 2048}}}}}
	normalizeFileSizes(result)
	if result.Media[0].Sources[0].FileSizeBytes != 0 {
		t.Fatalf("source size = %d, want 0", result.Media[0].Sources[0].FileSizeBytes)
	}
	if result.Media[0].FileSizeBytes != 2048 {
		t.Fatalf("item size = %d, want 2048", result.Media[0].FileSizeBytes)
	}
	if result.FileSizeBytes != 2048 {
		t.Fatalf("result size = %d, want 2048", result.FileSizeBytes)
	}
}

func TestInferStreamProfile(t *testing.T) {
	tests := []struct {
		name     string
		itemType string
		source   MediaSource
		want     StreamProfile
	}{
		{"image", "image", MediaSource{MIMEType: "image/jpeg"}, StreamProfileImage},
		{"audio_only", "audio", MediaSource{HasAudio: true}, StreamProfileAudioOnly},
		{"video_only_adaptive", "video", MediaSource{HasVideo: true}, StreamProfileVideoOnlyAdaptive},
		{"video_only_prog", "video", MediaSource{HasVideo: true, IsProgressive: true}, StreamProfileVideoOnlyProg},
		{"muxed_prog", "video", MediaSource{HasVideo: true, HasAudio: true}, StreamProfileMuxedProg},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := inferStreamProfile(tt.itemType, &tt.source); got != tt.want {
				t.Errorf("inferStreamProfile() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestInferExtensionPrefersMP4WhenVideoSourcesMixed(t *testing.T) {
	result := &Result{ContentType: "post", Media: []MediaItem{
		{Type: "video", Sources: []MediaSource{
			{Container: "webm", URL: "https://example.com/video.webm"},
			{Container: "mp4", URL: "https://example.com/video.mp4"},
		}},
	}}
	if got := inferExtension(result); got != "mp4" {
		t.Fatalf("inferExtension() = %q, want mp4", got)
	}
}

func TestSanitizeFilenamePreservesUnicodeScriptsAndStripsEmoji(t *testing.T) {
	got := SanitizeFilename("初音ミク 中文测试 Tiếng Việt 🌙.mp4", "download.bin")
	if got != "初音ミク_中文测试_Tiếng_Việt.mp4" {
		t.Fatalf("SanitizeFilename() = %q", got)
	}
}

func TestAttachmentDispositionIncludesUnicodeAndASCIIFallback(t *testing.T) {
	got := AttachmentDisposition("初音ミク_中文测试_Tiếng_Việt.mp4")
	if got == "" {
		t.Fatal("expected disposition")
	}
	if !containsAll(got, []string{"filename=", "filename*=UTF-8''", "%E5%88%9D%E9%9F%B3%E3%83%9F%E3%82%AF"}) {
		t.Fatalf("AttachmentDisposition() = %q", got)
	}
}

func TestSanitizeFilenameAvoidsWindowsReservedName(t *testing.T) {
	if got := SanitizeFilename("CON.mp4", "download.bin"); got != "CON_file.mp4" {
		t.Fatalf("SanitizeFilename() = %q", got)
	}
}

func containsAll(value string, parts []string) bool {
	for _, part := range parts {
		if !strings.Contains(value, part) {
			return false
		}
	}
	return true
}
