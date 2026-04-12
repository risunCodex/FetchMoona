package integration_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	api "fetchmoona/internal/api"
	extract "fetchmoona/internal/extract"
	logging "fetchmoona/internal/logging"
	"fetchmoona/internal/outbound"
	"fetchmoona/internal/platform/ytdlp"
)

type integrationRunner struct {
	output ytdlp.Output
	terr   error
}

func (r integrationRunner) Run(context.Context, string, ...string) (ytdlp.Output, error) {
	return r.output, r.terr
}

func TestExtractYouTubeRoute(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "testdata", "ytdlp_success.json"))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}

	guard, err := outbound.NewGuard(publicResolver{}, outbound.Options{})
	if err != nil {
		t.Fatalf("NewGuard() error = %v", err)
	}
	service := extract.NewService(extract.NewRegistry(), ytdlp.NewExtractor("yt-dlp", integrationRunner{output: ytdlp.Output{Stdout: data}}), guard, nil)
	logger, _ := logging.NewLogger(logging.Config{Level: "error", Format: "json"})
	router := api.NewRouter(logger, service, nil, nil, nil, api.RouterOptions{Health: api.HealthOptions{}})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewBufferString(`{"url":"https://youtu.be/demo123"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}
