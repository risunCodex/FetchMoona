package telegram

import (
	"errors"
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
	item := downloader.MediaItem{URL: "https://cdn.example/primary.mp4"}
	if got := mp3SourceURL(item); got != item.URL {
		t.Fatalf("mp3SourceURL() = %q, want primary stream", got)
	}
}

func TestMediaErrorClassClassifiesConversionFailures(t *testing.T) {
	if got := mediaErrorClass(errors.New("ffmpeg convert: convert failed: exit status 1")); got != "ffmpeg_failure" {
		t.Fatalf("mediaErrorClass(ffmpeg) = %q, want ffmpeg_failure", got)
	}
	if got := mediaErrorClass(errors.New("download failed: 403 Forbidden signature expired")); got != "upstream_expired" {
		t.Fatalf("mediaErrorClass(expired) = %q, want upstream_expired", got)
	}
	if !isExpiredMediaError(errors.New("cdn returned 410 gone")) {
		t.Fatal("isExpiredMediaError() must recognize 410")
	}
}
