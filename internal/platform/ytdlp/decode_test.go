package ytdlp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDecodeDumpAndMapResult(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "tests", "testdata", "ytdlp_success.json"))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}

	dump, err := DecodeDump(data)
	if err != nil {
		t.Fatalf("DecodeDump() error = %v", err)
	}

	result, err := MapResult("https://youtu.be/demo", dump)
	if err != nil {
		t.Fatalf("MapResult() error = %v", err)
	}
	if result.Platform != "youtube" {
		t.Fatalf("platform = %q, want youtube", result.Platform)
	}
	if result.ContentType != "post" {
		t.Fatalf("content type = %q, want post", result.ContentType)
	}
	if len(result.Media) == 0 {
		t.Fatal("expected media")
	}
	if result.Media[0].Index != 0 {
		t.Fatalf("unexpected index %d", result.Media[0].Index)
	}
	video := result.Media[0]
	if len(video.Sources) == 0 {
		t.Fatal("expected video sources")
	}
	if video.Sources[0].FormatID != "22" {
		t.Fatalf("format id = %q, want 22", video.Sources[0].FormatID)
	}
	if video.Sources[0].Container != "mp4" {
		t.Fatalf("container = %q, want mp4", video.Sources[0].Container)
	}
	if !video.Sources[0].HasAudio || !video.Sources[0].HasVideo || !video.Sources[0].IsProgressive {
		t.Fatalf("source flags = %#v, want progressive audio+video", video.Sources[0])
	}
	if len(result.Media) < 2 || result.Media[1].Type != "audio" {
		t.Fatalf("media = %#v, want audio item", result.Media)
	}
	if len(result.Media[1].Sources) == 0 || result.Media[1].Sources[0].FormatID != "140" {
		t.Fatalf("audio source = %#v, want format 140", result.Media[1].Sources)
	}
}

func TestDetectPlatform(t *testing.T) {
	dump := &Dump{ExtractorKey: "Rule34Video", WebpageURLDomain: "rule34video.com"}
	if got := detectPlatform("https://rule34video.com/video/1/demo", dump); got != "rule34video" {
		t.Fatalf("detectPlatform() = %q, want rule34video", got)
	}
}

func TestDetectPlatformFromDomainOnly(t *testing.T) {
	dump := &Dump{ExtractorKey: "Generic", WebpageURLDomain: "www.erome.com"}
	if got := detectPlatform("https://www.erome.com/a/demo", dump); got != "erome" {
		t.Fatalf("detectPlatform() = %q, want erome", got)
	}
}

func TestDetectPlatformFromExtractorOnly(t *testing.T) {
	dump := &Dump{ExtractorKey: "YoutubeComShorts"}
	if got := detectPlatform("https://youtube.com/shorts/demo", dump); got != "youtube" {
		t.Fatalf("detectPlatform() = %q, want youtube", got)
	}
}

func TestMapResultMarksDirectMP4SourcesProgressive(t *testing.T) {
	dump := &Dump{
		Title:            "demo",
		WebpageURL:       "https://www.eporner.com/video/demo",
		WebpageURLDomain: "eporner.com",
		ExtractorKey:     "Eporner",
		Formats: []Format{{
			FormatID:   "480p",
			URL:        "https://cdn.example.com/demo-480p.mp4",
			Ext:        "mp4",
			Protocol:   "https",
			Height:     480,
			VCodec:     "avc1",
			ACodec:     "none",
			Resolution: "480p",
		}},
	}

	result, err := MapResult("https://www.eporner.com/video/demo", dump)
	if err != nil {
		t.Fatalf("MapResult() error = %v", err)
	}
	if len(result.Media) == 0 || len(result.Media[0].Sources) == 0 {
		t.Fatalf("result media = %#v", result.Media)
	}
	source := result.Media[0].Sources[0]
	if !source.HasAudio || !source.IsProgressive {
		t.Fatalf("source flags = %#v, want progressive audio+video", source)
	}
	if source.Referer != "https://www.eporner.com/video/demo" || source.Origin != "https://www.eporner.com" {
		t.Fatalf("source headers = %#v", source)
	}
}

func TestMapResultMarksRule34StyleDirectMP4SourcesProgressive(t *testing.T) {
	dump := &Dump{
		Title:            "demo",
		WebpageURL:       "https://rule34video.com/video/demo",
		WebpageURLDomain: "rule34video.com",
		ExtractorKey:     "Rule34Video",
		Formats: []Format{{
			FormatID:   "1",
			URL:        "https://rule34video.com/get_file/demo_480p.mp4",
			Ext:        "mp4",
			Protocol:   "https",
			FormatNote: "480p",
			VCodec:     "avc1",
			ACodec:     "none",
		}},
	}

	result, err := MapResult("https://rule34video.com/video/demo", dump)
	if err != nil {
		t.Fatalf("MapResult() error = %v", err)
	}
	source := result.Media[0].Sources[0]
	if !source.HasVideo || !source.HasAudio || !source.IsProgressive {
		t.Fatalf("source flags = %#v", source)
	}
}

func TestMapResultDoesNotPromoteM3U8ToProgressive(t *testing.T) {
	dump := &Dump{
		Title:      "demo",
		WebpageURL: "https://video.example.com/watch/demo",
		Formats: []Format{{
			FormatID:   "hls-480",
			URL:        "https://cdn.example.com/demo_480p.m3u8",
			Ext:        "mp4",
			Protocol:   "m3u8_native",
			Height:     480,
			VCodec:     "avc1",
			ACodec:     "none",
			Resolution: "480p",
		}},
	}
	result, err := MapResult("https://video.example.com/watch/demo", dump)
	if err != nil {
		t.Fatalf("MapResult() error = %v", err)
	}
	source := result.Media[0].Sources[0]
	if source.HasAudio || source.IsProgressive {
		t.Fatalf("source flags = %#v, want non-progressive", source)
	}
}

func TestMapResultPromotesVideoItemWithoutCodecMetadata(t *testing.T) {
	dump := &Dump{
		Title:      "demo",
		WebpageURL: "https://video.example.com/watch/demo",
		Formats: []Format{{
			FormatID:   "480p",
			URL:        "https://cdn.example.com/demo_480p.mp4?token=1",
			Ext:        "mp4",
			Protocol:   "https",
			Height:     480,
			ACodec:     "none",
			Resolution: "480p",
		}},
	}
	result, err := MapResult("https://video.example.com/watch/demo", dump)
	if err != nil {
		t.Fatalf("MapResult() error = %v", err)
	}
	source := result.Media[0].Sources[0]
	if !source.HasAudio || !source.HasVideo || !source.IsProgressive {
		t.Fatalf("source flags = %#v", source)
	}
}

func TestVariantLabelFallsBackToQualityFromURL(t *testing.T) {
	if got := variantLabel(Format{URL: "https://example.com/video_480p.mp4", FormatID: "1"}); got != "480p" {
		t.Fatalf("variantLabel() = %q, want 480p", got)
	}
}

func TestInferredHeightFallsBackToQualityFromURL(t *testing.T) {
	if got := inferredHeight(Format{URL: "https://example.com/video_480p.mp4"}); got != 480 {
		t.Fatalf("inferredHeight() = %d, want 480", got)
	}
}

func TestMapResultPlaylistEntries(t *testing.T) {
	dump := &Dump{
		Title:            "gallery",
		WebpageURL:       "https://www.erome.com/a/demo",
		WebpageURLDomain: "erome.com",
		Entries: []Dump{
			{Thumbnail: "https://img.example.com/1.jpg", URL: "https://img.example.com/1.jpg", Ext: "jpg"},
			{Thumbnail: "https://img.example.com/2.jpg", URL: "https://img.example.com/2.jpg", Ext: "jpg"},
			{Thumbnail: "https://img.example.com/3.jpg", URL: "https://video.example.com/3.mp4", Ext: "mp4"},
		},
	}

	result, err := MapResult("https://www.erome.com/a/demo", dump)
	if err != nil {
		t.Fatalf("MapResult() error = %v", err)
	}
	if result.Platform != "erome" {
		t.Fatalf("platform = %q, want erome", result.Platform)
	}
	if result.ContentType != "post" {
		t.Fatalf("content type = %q, want post", result.ContentType)
	}
	if len(result.Media) != 3 {
		t.Fatalf("media len = %d, want 3", len(result.Media))
	}
}

func TestDecodeDumpInvalid(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "tests", "testdata", "ytdlp_invalid.json"))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if _, err := DecodeDump(data); err == nil {
		t.Fatal("expected decode error")
	}
}
