package telegram

import (
	"testing"

	"fetchmoona/internal/downloader"
)

func TestMP3SourceURLPrefersDedicatedAudioStream(t *testing.T) {
	item := downloader.MediaItem{
		URL:      "https://cdn.example/video-only.mp4",
		AudioURL: "https://cdn.example/audio-only.m4a",
	}
	if got, want := mp3SourceURL(item), item.AudioURL; got != want {
		t.Fatalf("mp3SourceURL() = %q, want dedicated audio URL %q", got, want)
	}
}

func TestMP3SourceURLFallsBackToPrimaryStream(t *testing.T) {
	item := downloader.MediaItem{URL: "https://cdn.example/progressive.mp4"}
	if got, want := mp3SourceURL(item), item.URL; got != want {
		t.Fatalf("mp3SourceURL() = %q, want primary URL %q", got, want)
	}
}
