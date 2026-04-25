package extract

import (
	"testing"
)

func TestResultBuilder(t *testing.T) {
	media := []MediaItem{
		{Index: 0, Type: "video", FileSizeBytes: 1024, Sources: []MediaSource{{URL: "https://example.com/video.mp4", FileSizeBytes: 1024}}},
	}

	result := NewResultBuilder("https://example.com/post/123", "twitter", "native").
		ContentType("video").
		Title("Test Post").
		Author("John Doe", "@johndoe").
		Engagement(1000, 50, 10, 5, 2).
		Media(media).
		Build()

	if result.SourceURL != "https://example.com/post/123" {
		t.Errorf("expected SourceURL to be https://example.com/post/123, got %s", result.SourceURL)
	}
	if result.Platform != "twitter" {
		t.Errorf("expected Platform to be twitter, got %s", result.Platform)
	}
	if result.ExtractProfile != "native" {
		t.Errorf("expected ExtractProfile to be native, got %s", result.ExtractProfile)
	}
	if result.ContentType != "video" {
		t.Errorf("expected ContentType to be video, got %s", result.ContentType)
	}
	if result.Visibility != "public" {
		t.Errorf("expected Visibility to be public, got %s", result.Visibility)
	}
	if result.Title != "Test Post" {
		t.Errorf("expected Title to be Test Post, got %s", result.Title)
	}
	if result.Author.Name != "John Doe" {
		t.Errorf("expected Author.Name to be John Doe, got %s", result.Author.Name)
	}
	if result.Author.Handle != "@johndoe" {
		t.Errorf("expected Author.Handle to be @johndoe, got %s", result.Author.Handle)
	}
	if result.Engagement.Views != 1000 {
		t.Errorf("expected Engagement.Views to be 1000, got %d", result.Engagement.Views)
	}
	if result.Engagement.Likes != 50 {
		t.Errorf("expected Engagement.Likes to be 50, got %d", result.Engagement.Likes)
	}
	if result.FileSizeBytes != 1024 {
		t.Errorf("expected FileSizeBytes to be 1024, got %d", result.FileSizeBytes)
	}
	if len(result.Media) != 1 {
		t.Errorf("expected Media length to be 1, got %d", len(result.Media))
	}
}

func TestResultBuilderDefaults(t *testing.T) {
	result := NewResultBuilder("https://example.com/post", "instagram", "native").Build()

	if result.ContentType != "post" {
		t.Errorf("expected default ContentType to be post, got %s", result.ContentType)
	}
	if result.Visibility != "public" {
		t.Errorf("expected default Visibility to be public, got %s", result.Visibility)
	}
}
