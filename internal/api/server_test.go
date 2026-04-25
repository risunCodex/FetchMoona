package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fetchmoona/internal/extract"
)

type stubExtractService struct{ result *extract.Result }

func (s stubExtractService) Extract(ctx context.Context, rawURL string, opts extract.ExtractOptions) (*extract.Result, error) {
	return s.result, nil
}

func TestExtractRouteSuccessEnvelope(t *testing.T) {
	svc := stubExtractService{result: &extract.Result{SourceURL: "https://example.com/post", Platform: "x", ContentType: "video", Media: []extract.MediaItem{{Type: "video", Sources: []extract.MediaSource{{URL: "https://cdn.example.com/a.mp4", FileSizeBytes: 1, HasVideo: true, HasAudio: true, IsProgressive: true}}}}}}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/extract", strings.NewReader(`{"url":"https://example.com/post"}`))
	w := httptest.NewRecorder()
	NewMux(nil, svc, nil, nil, nil, RouterOptions{}).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	var payload map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["success"] != true || payload["data"] == nil {
		t.Fatalf("bad envelope: %#v", payload)
	}
}

func TestExtractRouteMissingServiceErrorEnvelope(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/extract", strings.NewReader(`{"url":"https://example.com/post"}`))
	w := httptest.NewRecorder()
	NewMux(nil, nil, nil, nil, nil, RouterOptions{}).ServeHTTP(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", w.Code)
	}
	var payload struct {
		Success bool `json:"success"`
		Error   struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Success || payload.Error.Code != "extract_service_unavailable" {
		t.Fatalf("bad error payload: %#v", payload)
	}
}
