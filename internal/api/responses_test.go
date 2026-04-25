package api

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"fetchmoona/internal/extract"
)

func TestBuildExtractResponse(t *testing.T) {
	t.Run("nil result", func(t *testing.T) {
		out := buildExtractResponse(nil)
		if out.URL != "" || out.Platform != "" {
			t.Error("expected zero value for nil result")
		}
	})

	t.Run("basic fields", func(t *testing.T) {
		result := &extract.Result{
			SourceURL:   "  https://example.com  ",
			Platform:    "  youtube  ",
			ContentType: "video",
			Title:       "  My Video  ",
			Media: []extract.MediaItem{
				{
					Index: 0,
					Type:  "video",
					Sources: []extract.MediaSource{
						{URL: "https://cdn.example.com/v.mp4", FileSizeBytes: 100},
					},
				},
			},
		}
		out := buildExtractResponse(result)
		if out.URL != "https://example.com" {
			t.Errorf("URL=%q", out.URL)
		}
		if out.Platform != "youtube" {
			t.Errorf("Platform=%q", out.Platform)
		}
		if out.Title != "My Video" {
			t.Errorf("Title=%q", out.Title)
		}
		if len(out.Media) != 1 {
			t.Errorf("Media len=%d", len(out.Media))
		}
	})
}

func TestFilterAndMapMedia(t *testing.T) {
	tests := []struct {
		name      string
		items     []extract.MediaItem
		wantCount int
	}{
		{
			name:      "empty",
			items:     nil,
			wantCount: 0,
		},
		{
			name: "item with no sources skipped",
			items: []extract.MediaItem{
				{Index: 0, Type: "video", Sources: []extract.MediaSource{}},
			},
			wantCount: 0,
		},
		{
			name: "negative size source filtered",
			items: []extract.MediaItem{
				{Index: 0, Type: "video", Sources: []extract.MediaSource{
					{URL: "https://x.com/v.mp4", FileSizeBytes: -1},
				}},
			},
			wantCount: 0,
		},
		{
			name: "valid source kept",
			items: []extract.MediaItem{
				{Index: 0, Type: "video", Sources: []extract.MediaSource{
					{URL: "https://x.com/v.mp4", FileSizeBytes: 500},
				}},
			},
			wantCount: 1,
		},
		{
			name: "needs_merge set for video-only adaptive",
			items: []extract.MediaItem{
				{Index: 0, Type: "video", Sources: []extract.MediaSource{
					{URL: "https://x.com/v.mp4", StreamProfile: extract.StreamProfileVideoOnlyAdaptive},
				}},
			},
			wantCount: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := filterAndMapMedia(tc.items)
			if len(out) != tc.wantCount {
				t.Errorf("got %d items, want %d", len(out), tc.wantCount)
			}
			if tc.name == "needs_merge set for video-only adaptive" && len(out) == 1 {
				if !out[0].Sources[0].NeedsMerge {
					t.Error("expected NeedsMerge=true for video-only adaptive")
				}
			}
		})
	}
}

func TestWriteJSON(t *testing.T) {
	w := httptest.NewRecorder()
	writeJSON(w, 200, map[string]string{"key": "value"})

	if ct := w.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("Content-Type=%q", ct)
	}
	if w.Code != 200 {
		t.Errorf("status=%d", w.Code)
	}
	var out map[string]string
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out["key"] != "value" {
		t.Errorf("body key=%q", out["key"])
	}
}
