package integration_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	api "fetchmoona/internal/api"
	extract "fetchmoona/internal/extract"
	logging "fetchmoona/internal/logging"
	"fetchmoona/internal/outbound"
	twitterplatform "fetchmoona/internal/platform/twitter"
)

type fakeHTTPClient struct {
	body []byte
	code int
}

func (c fakeHTTPClient) Get(context.Context, string, map[string]string) (*http.Response, error) {
	return &http.Response{
		StatusCode: c.code,
		Body:       io.NopCloser(bytes.NewReader(c.body)),
		Header:     make(http.Header),
	}, nil
}

func TestExtractTwitterRoute(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "testdata", "x_syndication_success.json"))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}

	guard, err := outbound.NewGuard(publicResolver{}, outbound.Options{})
	if err != nil {
		t.Fatalf("NewGuard() error = %v", err)
	}
	twitterExtractor := twitterplatform.NewExtractor(twitterplatform.NewClient(fakeHTTPClient{body: data, code: http.StatusOK}, twitterplatform.DefaultSyndicationBaseURL))
	registry := extract.NewRegistry(extract.Entry{Platform: "twitter", Extractor: twitterExtractor})
	service := extract.NewService(registry, nil, guard, nil)
	logger, _ := logging.NewLogger(logging.Config{Level: "error", Format: "json"})
	router := api.NewRouter(logger, service, nil, nil, nil, api.RouterOptions{Health: api.HealthOptions{}})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewBufferString(`{"url":"https://x.com/fetchmoona/status/123"}`))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}
