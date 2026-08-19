package server

import (
	"os"
	"strings"
	"testing"
)

func TestDockerfileHasPinnedInputsAndHealthcheck(t *testing.T) {
	dockerfile, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatalf("ReadFile Dockerfile: %v", err)
	}
	content := string(dockerfile)

	checks := []struct {
		desc string
		want string
	}{
		{"non-root user", "USER fetchmoona"},
		{"healthcheck endpoint", "HEALTHCHECK"},
		{"readiness URL", "http://127.0.0.1:8080/health/ready"},
		{"pinned deno", "DENO_VERSION="},
		{"deno checksum", "DENO_SHA256="},
		{"pinned yt-dlp", "YTDLP_VERSION="},
		{"pinned curl_cffi", "CURL_CFFI_VERSION="},
		{"multi-stage builder", "FROM golang:1.24-bookworm AS builder"},
		{"stripped binary", "-ldflags=\"-s -w\""},
	}

	for _, tc := range checks {
		if !strings.Contains(content, tc.want) {
			t.Errorf("Dockerfile missing %s (want %q)", tc.desc, tc.want)
		}
	}
}
