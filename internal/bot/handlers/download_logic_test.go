package handlers

import (
	"testing"

	botconfig "fetchmoona/internal/bot/config"
	"fetchmoona/internal/bot/services"
)

func TestExceedsKnownUploadLimitUsesMetadataSize(t *testing.T) {
	dlSvc := services.NewDownloadService(&botconfig.Config{MaxFileSize: 40 * 1024 * 1024})

	if !exceedsKnownUploadLimit(dlSvc, services.Format{Quality: "1080p", FileSizeBytes: 41 * 1024 * 1024}) {
		t.Fatal("expected oversize metadata to short-circuit upload")
	}
	if exceedsKnownUploadLimit(dlSvc, services.Format{Quality: "720p", FileSizeBytes: 20 * 1024 * 1024}) {
		t.Fatal("did not expect in-limit metadata to short-circuit upload")
	}
}

func TestAlbumExceedsKnownUploadLimitUsesMetadataSize(t *testing.T) {
	dlSvc := services.NewDownloadService(&botconfig.Config{MaxFileSize: 40 * 1024 * 1024})
	media := &services.Media{Items: []services.Item{
		{Sources: []services.Format{{Quality: "1080p", FileSizeBytes: 25 * 1024 * 1024}}},
		{Sources: []services.Format{{Quality: "1080p", FileSizeBytes: 25 * 1024 * 1024}}},
	}}

	if !albumExceedsKnownUploadLimit(dlSvc, media, "1080p") {
		t.Fatal("expected total known album size to short-circuit upload")
	}
}
