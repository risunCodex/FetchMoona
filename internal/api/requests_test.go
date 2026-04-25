package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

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
