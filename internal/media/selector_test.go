package media

import (
	"testing"

	"fetchmoona/internal/extract"
)

func TestSelectPrefersProgressiveMP4WithAudio(t *testing.T) {
	result := &extract.Result{Media: []extract.MediaItem{{Type: "video", Sources: []extract.MediaSource{
		{FormatID: "18", URL: "https://video.example.com/360.mp4", Container: "mp4", Height: 360, HasAudio: true, HasVideo: true, IsProgressive: true},
		{FormatID: "22", URL: "https://video.example.com/720.mp4", Container: "mp4", Height: 720, HasAudio: true, HasVideo: true, IsProgressive: true},
	}}}}

	selection, err := Select(result, "720p", "mp4")
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if selection.Mode != "progressive" {
		t.Fatalf("mode = %q, want progressive", selection.Mode)
	}
	if selection.Video == nil || selection.Video.FormatID != "22" {
		t.Fatalf("selected video = %#v, want format 22", selection.Video)
	}
	if len(selection.SelectedIDs) != 1 || selection.SelectedIDs[0] != "22" {
		t.Fatalf("selected ids = %#v", selection.SelectedIDs)
	}
}

func TestSelectPrefersSeparateMP4AndM4A(t *testing.T) {
	result := &extract.Result{Media: []extract.MediaItem{
		{Type: "video", Sources: []extract.MediaSource{
			{FormatID: "135", URL: "https://video.example.com/480.mp4", Container: "mp4", Height: 480, HasVideo: true},
			{FormatID: "247", URL: "https://video.example.com/480.webm", Container: "webm", Height: 480, HasVideo: true},
		}},
		{Type: "audio", Sources: []extract.MediaSource{
			{FormatID: "251", URL: "https://video.example.com/audio.webm", Container: "webm", HasAudio: true},
			{FormatID: "140", URL: "https://video.example.com/audio.m4a", Container: "m4a", HasAudio: true},
		}},
	}}

	selection, err := Select(result, "480p", "mp4")
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if selection.Mode != "separate" {
		t.Fatalf("mode = %q, want separate", selection.Mode)
	}
	if selection.Video == nil || selection.Video.FormatID != "135" {
		t.Fatalf("selected video = %#v, want format 135", selection.Video)
	}
	if selection.Audio == nil || selection.Audio.FormatID != "140" {
		t.Fatalf("selected audio = %#v, want format 140", selection.Audio)
	}
}

func TestSelectFallsBackToLowerProgressiveQuality(t *testing.T) {
	result := &extract.Result{Media: []extract.MediaItem{{Type: "video", Sources: []extract.MediaSource{
		{FormatID: "18", URL: "https://video.example.com/360.mp4", Container: "mp4", Height: 360, HasAudio: true, HasVideo: true, IsProgressive: true},
		{FormatID: "22", URL: "https://video.example.com/720.mp4", Container: "mp4", Height: 720, HasAudio: true, HasVideo: true, IsProgressive: true},
	}}}}

	selection, err := Select(result, "480p", "mp4")
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if selection.Video == nil || selection.Video.FormatID != "18" {
		t.Fatalf("selected video = %#v, want lower 360p fallback", selection.Video)
	}
}

func TestSelectPrefersSeparateOverLowerProgressiveForMP4(t *testing.T) {
	result := &extract.Result{Media: []extract.MediaItem{
		{Type: "video", Sources: []extract.MediaSource{
			{FormatID: "18", URL: "https://video.example.com/360.mp4", Container: "mp4", Height: 360, HasAudio: true, HasVideo: true, IsProgressive: true},
			{FormatID: "135", URL: "https://video.example.com/480.mp4", Container: "mp4", Height: 480, HasVideo: true},
		}},
		{Type: "audio", Sources: []extract.MediaSource{{FormatID: "140", URL: "https://video.example.com/audio.m4a", Container: "m4a", HasAudio: true}}},
	}}

	selection, err := Select(result, "480p", "mp4")
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if selection.Mode != "separate" {
		t.Fatalf("mode = %q, want separate", selection.Mode)
	}
	if selection.Video == nil || selection.Video.FormatID != "135" {
		t.Fatalf("selected video = %#v, want format 135", selection.Video)
	}
}

func TestSelectNoMatch(t *testing.T) {
	_, err := Select(&extract.Result{}, "480p", "mp4")
	if err == nil {
		t.Fatal("expected selector error")
	}
	if appErr := extract.AsAppError(err); appErr == nil || appErr.CodeValue() != "selector_no_match" {
		t.Fatalf("error = %#v, want selector_no_match", err)
	}
}

func TestSelectUsesVideoItemWhenSourceMissingHasVideoFlag(t *testing.T) {
	result := &extract.Result{Media: []extract.MediaItem{{Type: "video", Sources: []extract.MediaSource{{
		FormatID:      "480p",
		URL:           "https://video.example.com/480.mp4",
		Container:     "mp4",
		Height:        480,
		HasAudio:      true,
		IsProgressive: true,
	}}}}}
	selection, err := Select(result, "480p", "mp4")
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if selection.Mode != "progressive" || selection.Video == nil || selection.Video.FormatID != "480p" {
		t.Fatalf("selection = %#v", selection)
	}
}

func TestSelectInfersHeightFromSourceURL(t *testing.T) {
	result := &extract.Result{Media: []extract.MediaItem{{Type: "video", Sources: []extract.MediaSource{{
		FormatID:      "1",
		URL:           "https://video.example.com/demo_480p.mp4",
		Container:     "mp4",
		HasAudio:      true,
		HasVideo:      true,
		IsProgressive: true,
	}}}}}
	selection, err := Select(result, "480p", "mp4")
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if selection.Video == nil || selection.Video.Height != 480 {
		t.Fatalf("selection video = %#v", selection.Video)
	}
}

func TestCollectCandidatesDedupesSameURLPreferringRicherMetadata(t *testing.T) {
	result := &extract.Result{Media: []extract.MediaItem{{Type: "video", Sources: []extract.MediaSource{
		{URL: "https://video.example.com/demo.mp4", Container: "mp4", HasVideo: true},
		{URL: "https://video.example.com/demo.mp4", Container: "mp4", HasVideo: true, Height: 480, Quality: "480p", FileSizeBytes: 123},
	}}}}
	videos, _ := collectCandidates(result)
	if len(videos) != 1 {
		t.Fatalf("video count = %d, want 1", len(videos))
	}
	if videos[0].Height != 480 || videos[0].Quality != "480p" {
		t.Fatalf("video = %#v", videos[0])
	}
}
