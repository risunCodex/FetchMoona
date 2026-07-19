package ytdlp

import (
	"encoding/json"
	"testing"
)

func TestMapToResultPlaylistPartialEntries(t *testing.T) {
	raw := `{
		"_type": "playlist",
		"id": "DasQYqyFOjO",
		"title": "Post by amyuangel",
		"extractor": "instagram",
		"uploader": "amyuangel",
		"entries": [
			{
				"id": "a",
				"title": "Video by amyuangel",
				"thumbnail": "https://cdn.example/a.jpg",
				"formats": []
			},
			{
				"id": "b",
				"title": "Video by amyuangel",
				"ext": "mp4",
				"url": "https://cdn.example/b.mp4",
				"formats": [
					{
						"format_id": "0",
						"ext": "mp4",
						"url": "https://cdn.example/b.mp4",
						"vcodec": "avc1",
						"acodec": "mp4a",
						"width": 720,
						"height": 1280,
						"protocol": "https"
					}
				]
			},
			null,
			{
				"id": "c",
				"thumbnail": "https://cdn.example/c.jpg",
				"formats": []
			}
		]
	}`

	var dump Dump
	if err := json.Unmarshal([]byte(raw), &dump); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	result := mapToResult(&dump)
	if result.Platform != "instagram" {
		t.Fatalf("platform = %q, want instagram", result.Platform)
	}
	if result.ContentType != "carousel" {
		t.Fatalf("content type = %q, want carousel", result.ContentType)
	}
	if len(result.Media) != 3 {
		t.Fatalf("media len = %d, want 3 (partial success)", len(result.Media))
	}
	if result.Media[0].Ext != "jpg" || result.Media[0].URL != "https://cdn.example/a.jpg" {
		t.Fatalf("entry0 = %#v, want thumbnail fallback", result.Media[0])
	}
	if result.Media[1].Ext != "mp4" || result.Media[1].URL != "https://cdn.example/b.mp4" {
		t.Fatalf("entry1 = %#v, want video", result.Media[1])
	}
	if result.Media[2].Ext != "jpg" || result.Media[2].URL != "https://cdn.example/c.jpg" {
		t.Fatalf("entry2 = %#v, want thumbnail fallback", result.Media[2])
	}
}

func TestMapToResultSingleStillWorks(t *testing.T) {
	raw := `{
		"id": "abc",
		"title": "clip",
		"extractor": "youtube",
		"uploader": "chan",
		"formats": [
			{
				"format_id": "18",
				"ext": "mp4",
				"url": "https://cdn.example/v.mp4",
				"vcodec": "avc1",
				"acodec": "mp4a",
				"width": 640,
				"height": 360,
				"protocol": "https"
			}
		]
	}`
	var dump Dump
	if err := json.Unmarshal([]byte(raw), &dump); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	result := mapToResult(&dump)
	if result.ContentType != "video" {
		t.Fatalf("content type = %q, want video", result.ContentType)
	}
	if len(result.Media) == 0 || result.Media[0].URL != "https://cdn.example/v.mp4" {
		t.Fatalf("media = %#v", result.Media)
	}
}
