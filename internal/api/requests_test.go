package api

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/storage"
)

type overloadedJobServiceStub struct{}
type artifactStoreStub struct{}

func (overloadedJobServiceStub) Create(string, storage.JobRunner) (*storage.Job, error) {
	return nil, errors.New("too many concurrent jobs")
}

func (overloadedJobServiceStub) Get(string) (*storage.Job, error) {
	return nil, errors.New("not implemented")
}

func (overloadedJobServiceStub) Artifact(string) (*storage.Job, *storage.Artifact, error) {
	return nil, nil, errors.New("not implemented")
}

func (overloadedJobServiceStub) ActiveCount() int { return 0 }

func (artifactStoreStub) SaveFile(string, string, string, int64) (*storage.Artifact, error) {
	return nil, errors.New("not implemented")
}

func TestValidateCookieSize(t *testing.T) {
	tests := []struct {
		name    string
		cookie  string
		wantErr bool
	}{
		{"empty", "", false},
		{"within limit", strings.Repeat("a", 16384), false},
		{"exceeds limit", strings.Repeat("a", 16385), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateCookieSize(tc.cookie)
			if (err != nil) != tc.wantErr {
				t.Errorf("got err=%v, wantErr=%v", err, tc.wantErr)
			}
		})
	}
}

func TestValidateOutputSize(t *testing.T) {
	tests := []struct {
		name     string
		size     int64
		maxBytes int64
		wantErr  bool
	}{
		{"no limit", 999999, 0, false},
		{"within limit", 100, 200, false},
		{"at limit", 200, 200, false},
		{"exceeds limit", 201, 200, true},
		{"negative max", 100, -1, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateOutputSize(tc.size, tc.maxBytes)
			if (err != nil) != tc.wantErr {
				t.Errorf("got err=%v, wantErr=%v", err, tc.wantErr)
			}
		})
	}
}

func TestNormalizeMediaFields(t *testing.T) {
	req := &MediaRequest{
		URL:       "  https://example.com  ",
		Filename:  "  file.mp4  ",
		Platform:  "  youtube  ",
		Quality:   "  1080p  ",
		UserAgent: "  Mozilla  ",
		Format:    "  mp4  ",
		VideoURL:  "  https://v.example.com  ",
		AudioURL:  "  https://a.example.com  ",
	}
	req.Auth.Cookie = "  cookie=abc  "
	normalizeMediaFields(req)

	if req.URL != "https://example.com" {
		t.Errorf("URL not trimmed: %q", req.URL)
	}
	if req.Filename != "file.mp4" {
		t.Errorf("Filename not trimmed: %q", req.Filename)
	}
	if req.Auth.Cookie != "cookie=abc" {
		t.Errorf("Cookie not trimmed: %q", req.Auth.Cookie)
	}
}

func TestDecodeJSONBody(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{"valid", `{"url":"https://example.com"}`, false},
		{"invalid json", `{bad json}`, true},
		{"unknown field", `{"url":"x","unknown_field":"y"}`, true},
		{"empty body", ``, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(tc.body))
			_, err := decodeJSONBody[ExtractRequest](r)
			if (err != nil) != tc.wantErr {
				t.Errorf("got err=%v, wantErr=%v", err, tc.wantErr)
			}
		})
	}
}

func TestCreateAsyncJobMapsCapacityErrorToRateLimited(t *testing.T) {
	_, err := createAsyncJob(
		RouterOptions{Jobs: overloadedJobServiceStub{}, ArtifactStore: artifactStoreStub{}},
		nil,
		nil,
		nil,
		nil,
		JobRequest{Type: "download", MediaRequest: MediaRequest{URL: "https://example.com/post"}},
	)
	if err == nil {
		t.Fatal("expected rate-limited error")
	}

	appErr := extract.AsAppError(err)
	if appErr == nil {
		t.Fatalf("expected app error, got: %v", err)
	}
	if appErr.Kind != extract.KindRateLimited {
		t.Fatalf("kind = %q, want %q", appErr.Kind, extract.KindRateLimited)
	}
	if appErr.CodeValue() != "job_over_capacity" {
		t.Fatalf("code = %q, want job_over_capacity", appErr.CodeValue())
	}
	if !appErr.Retryable {
		t.Fatal("expected retryable rate-limited error")
	}
}
