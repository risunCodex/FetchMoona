package logging

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestNewLoggerPrettyRendersReadableLine(t *testing.T) {
	buf := new(bytes.Buffer)
	logger, err := NewLogger(Config{Level: "info", Format: "pretty", Output: buf})
	if err != nil {
		t.Fatalf("NewLogger() error = %v", err)
	}
	logger.InfoContext(context.Background(), "server_starting", slog.String("addr", ":8090"), slog.String("request_id", "abc123"))
	out := buf.String()
	if !strings.Contains(out, "Server Starting") || !strings.Contains(out, "addr=:8090") || !strings.Contains(out, "id=abc123") {
		t.Fatalf("pretty output = %q", out)
	}
}

func TestPrettyLoggerHumanizesExtractStage(t *testing.T) {
	buf := new(bytes.Buffer)
	logger, err := NewLogger(Config{Level: "info", Format: "pretty", Output: buf})
	if err != nil {
		t.Fatalf("NewLogger() error = %v", err)
	}
	logger.InfoContext(context.Background(), "extract_stage", slog.String("request_id", "b4ae10485543bc67"), slog.String("stage", "native_extract"), slog.String("platform", "threads"), slog.String("url", "https://www.threads.com/@_amit_edition_/post/DU2-yjvEwEM"))
	out := buf.String()
	if !strings.Contains(out, "Extract Start") || !strings.Contains(out, "threads") || !strings.Contains(out, "id=b4ae1048") || !strings.Contains(out, "/@_amit_edition_/post/DU2-yjvEwEM") {
		t.Fatalf("pretty output = %q", out)
	}
}

func TestPrettyLoggerHumanizesHTTPRequest(t *testing.T) {
	buf := new(bytes.Buffer)
	logger, err := NewLogger(Config{Level: "info", Format: "pretty", Output: buf})
	if err != nil {
		t.Fatalf("NewLogger() error = %v", err)
	}
	logger.InfoContext(context.Background(), "http_request", slog.String("request_id", "b4ae10485543bc67"), slog.String("method", "POST"), slog.String("path", "/api/v1/extract"), slog.Int("status", 200), slog.String("duration", "3.330304s"))
	out := buf.String()
	if !strings.Contains(out, "HTTP Request") || !strings.Contains(out, "POST /api/v1/extract") || !strings.Contains(out, "200") || !strings.Contains(out, "3.33s") {
		t.Fatalf("pretty output = %q", out)
	}
}

func TestPrintStartupBannerPrettyWritesBanner(t *testing.T) {
	buf := new(bytes.Buffer)
	PrintStartupBanner(buf, ":8090", map[string]string{"grab": "native"}, "pretty")
	out := buf.String()
	if !strings.Contains(out, "FetchMoona") && !strings.Contains(out, "API") {
		t.Fatalf("banner output = %q", out)
	}
	if !strings.Contains(out, "grab=native") {
		t.Fatalf("banner output = %q", out)
	}
}
