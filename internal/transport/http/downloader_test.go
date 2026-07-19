package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fetchmoona/internal/downloader"
)

func TestRespondServiceErrorDoesNotExposeExtractorDetails(t *testing.T) {
	upstreamURL := "https://source.example/" + strings.Repeat("x", 600)
	request := httptest.NewRequest(http.MethodPost, "/v1/extract", nil)
	recorder := httptest.NewRecorder()

	respondServiceError(request, recorder, downloader.Upstream("source rejected request", errors.New(upstreamURL)))

	var response Response
	if err := json.NewDecoder(recorder.Result().Body).Decode(&response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadGateway)
	}
	if response.Message == "" || len(response.Message) > 300 {
		t.Fatalf("message = %q, want concise user-facing text", response.Message)
	}
	if strings.Contains(response.Message, "source.example") || strings.Contains(response.Message, "https://") {
		t.Fatalf("message leaked upstream URL: %q", response.Message)
	}
}

func TestRespondServiceErrorUnwrapsExtractorError(t *testing.T) {
	recorder := httptest.NewRecorder()
	wrapped := fmt.Errorf("provider extraction failed: %w", downloader.Upstream("provider rejected request", errors.New("upstream response")))
	respondServiceError(httptest.NewRequest(http.MethodPost, "/v1/extract", nil), recorder, wrapped)

	var response Response
	if err := json.NewDecoder(recorder.Result().Body).Decode(&response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if recorder.Code != http.StatusBadGateway || response.Error != string(downloader.KindUpstream) {
		t.Fatalf("response = %#v, status = %d", response, recorder.Code)
	}
}

func TestRespondServiceErrorUsesConciseBadRequestMessage(t *testing.T) {
	recorder := httptest.NewRecorder()
	respondServiceError(httptest.NewRequest(http.MethodPost, "/v1/extract", nil), recorder, downloader.BadRequest(strings.Repeat("invalid request ", 100)))

	var response Response
	if err := json.NewDecoder(recorder.Result().Body).Decode(&response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if recorder.Code != http.StatusBadRequest || response.Error != string(downloader.KindBadRequest) {
		t.Fatalf("response = %#v, status = %d", response, recorder.Code)
	}
	if strings.Contains(response.Message, "invalid request invalid") || len(response.Message) > 300 {
		t.Fatalf("message leaked extractor details: %q", response.Message)
	}
}
