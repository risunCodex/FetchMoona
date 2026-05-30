package ytdlp

import (
	"context"
	"strings"

	"fetchmoona/internal/extract"
)

// classifyError maps yt-dlp subprocess failures to structured extract errors.
func classifyError(ctx context.Context, err error, stderr string) error {
	lower := strings.ToLower(stderr)

	// Context errors.
	if ctx.Err() == context.DeadlineExceeded || strings.Contains(lower, "timed out") || strings.Contains(lower, "timeout") {
		return extract.Timeout("ytdlp: extraction timed out")
	}
	if ctx.Err() == context.Canceled {
		return ctx.Err()
	}

	// Auth required.
	authPatterns := []string{
		"sign in to confirm",
		"login required",
		"private video",
		"this video is private",
		"members-only",
		"join this channel",
		"age-restricted",
	}
	for _, p := range authPatterns {
		if strings.Contains(lower, p) {
			return extract.AuthRequired()
		}
	}

	// Unsupported URL.
	if strings.Contains(lower, "unsupported url") || strings.Contains(lower, "no suitable extractor") {
		return extract.Unsupported("ytdlp: unsupported URL")
	}

	// Upstream failures.
	upstreamPatterns := []string{
		"unable to download webpage",
		"http error 429",
		"http error 500",
		"http error 502",
		"http error 503",
		"http error 504",
		"connection refused",
		"connection reset",
		"name or service not known",
	}
	for _, p := range upstreamPatterns {
		if strings.Contains(lower, p) {
			return extract.Upstream("ytdlp: "+truncateStderr(stderr), err)
		}
	}

	// Generic failure.
	msg := truncateStderr(stderr)
	if msg == "" {
		msg = err.Error()
	}
	return extract.Upstream("ytdlp: "+msg, err)
}

// truncateStderr returns the first meaningful line of stderr, capped at 200 chars.
func truncateStderr(stderr string) string {
	stderr = strings.TrimSpace(stderr)
	if stderr == "" {
		return ""
	}
	// Take first non-empty line.
	lines := strings.SplitN(stderr, "\n", 5)
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "WARNING:") {
			if len(line) > 200 {
				return line[:200]
			}
			return line
		}
	}
	if len(stderr) > 200 {
		return stderr[:200]
	}
	return stderr
}
