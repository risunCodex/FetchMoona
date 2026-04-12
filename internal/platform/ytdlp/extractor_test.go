package ytdlp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	extract "fetchmoona/internal/extract"
)

type runnerStub struct {
	output Output
	err    error
}

func (r runnerStub) Run(context.Context, string, ...string) (Output, error) {
	return r.output, r.err
}

func TestExtractorMatch(t *testing.T) {
	args := buildArgs("https://example.com/video", CommandOptions{})
	if len(args) == 0 {
		t.Fatal("expected args")
	}
	if args[0] != "--ignore-config" {
		t.Fatalf("expected hardened args, got %v", args)
	}
	if args[len(args)-2] != "--" {
		t.Fatalf("expected option terminator before url, got %v", args)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--socket-timeout 20") || !strings.Contains(joined, "--extractor-retries 2") {
		t.Fatalf("expected retry and timeout args, got %v", args)
	}
}

func TestExtractorCommandFailure(t *testing.T) {
	extractor := NewExtractor("yt-dlp", runnerStub{output: Output{Stderr: []byte("failed")}, err: errors.New("exit status 1")})
	_, err := extractor.Extract(context.Background(), "https://youtu.be/demo", extract.ExtractOptions{})
	if !extract.IsKind(err, extract.KindExtractionFailed) {
		t.Fatalf("expected extraction failed error, got %v", err)
	}
}

func TestExtractorUnsupported(t *testing.T) {
	extractor := NewExtractor("yt-dlp", runnerStub{output: Output{Stderr: []byte("ERROR: Unsupported URL")}, err: errors.New("exit status 1")})
	_, err := extractor.Extract(context.Background(), "https://example.com/unsupported", extract.ExtractOptions{})
	if !extract.IsKind(err, extract.KindUnsupportedPlatform) {
		t.Fatalf("expected unsupported platform error, got %v", err)
	}
}

func TestExtractorMapsUpstreamFailure(t *testing.T) {
	extractor := NewExtractor("yt-dlp", runnerStub{output: Output{Stderr: []byte("ERROR: [Eporner] demo: Unable to download webpage: connection refused")}, err: errors.New("exit status 1")})
	_, err := extractor.Extract(context.Background(), "https://www.eporner.com/video/demo", extract.ExtractOptions{})
	if !extract.IsKind(err, extract.KindUpstreamFailure) {
		t.Fatalf("expected upstream failure error, got %v", err)
	}
}

func TestExtractorMapsTimeout(t *testing.T) {
	extractor := NewExtractor("yt-dlp", runnerStub{output: Output{Stderr: []byte("ERROR: request timed out")}, err: context.DeadlineExceeded})
	_, err := extractor.Extract(context.Background(), "https://example.com/video", extract.ExtractOptions{})
	if !extract.IsKind(err, extract.KindTimeout) {
		t.Fatalf("expected timeout error, got %v", err)
	}
}

func TestExtractorSuccess(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "tests", "testdata", "ytdlp_success.json"))
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	extractor := NewExtractor("yt-dlp", runnerStub{output: Output{Stdout: data}})
	result, err := extractor.Extract(context.Background(), "https://youtu.be/demo", extract.ExtractOptions{})
	if err != nil {
		t.Fatalf("Extract() error = %v", err)
	}
	if result.Platform != "youtube" {
		t.Fatalf("platform = %q, want youtube", result.Platform)
	}
}

func TestSplitCookiesSanitizesDangerousInput(t *testing.T) {
	parts := splitCookies("session=abc123; bad\nname=value; ct0=token\r\n")
	if len(parts) != 2 {
		t.Fatalf("expected 2 sanitized cookies, got %d", len(parts))
	}
	if parts[0].name != "session" || parts[1].name != "ct0" {
		t.Fatalf("unexpected cookie parts: %#v", parts)
	}
}

func TestCookieDomain(t *testing.T) {
	if got := cookieDomain("https://www.erome.com/a/demo"); got != ".erome.com" {
		t.Fatalf("cookieDomain() = %q", got)
	}
}
