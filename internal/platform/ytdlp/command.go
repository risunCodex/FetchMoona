// Package ytdlp provides a universal media extractor via yt-dlp subprocess.
// It handles any URL not claimed by native platform extractors.
package ytdlp

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/workspace"
)

const (
	maxOutputBytes     = 8 << 20  // 8 MB max stdout
	maxCookieBytes     = 16 << 10 // 16 KB max cookie file
	socketTimeout      = "30"
	extractorRetries   = "3"
	retrySleep         = "extractor:1"
	poolAcquireTimeout = 30 * time.Second
)

// ytdlpPool limits concurrent yt-dlp processes to prevent OOM.
// Buffered channel acts as a semaphore: fill to acquire, drain to release.
var ytdlpPool = make(chan struct{}, 8)

// Cached yt-dlp binary path â€” resolved once on first use.
var (
	ytdlpBinaryPath string
	ytdlpBinaryOnce sync.Once
)

// CommandOptions configures the yt-dlp subprocess invocation.
type CommandOptions struct {
	CookieHeader string // raw Cookie header value (optional)
	URL          string
}

// buildArgs constructs yt-dlp CLI arguments for metadata-only extraction.
func buildArgs(opts CommandOptions) []string {
	args := []string{
		"--ignore-config",
		"--no-config-locations",
		"--dump-single-json",
		"--no-warnings",
		"--no-playlist",
		"--skip-download",
		"--ignore-no-formats-error",
		"--socket-timeout", socketTimeout,
		"--extractor-retries", extractorRetries,
		"--retry-sleep", retrySleep,
	}
	return args
}

// validateURL checks that the URL uses an allowed scheme before passing to yt-dlp.
func validateURL(rawURL string) error {
	lower := strings.ToLower(rawURL)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return fmt.Errorf("ytdlp: unsupported URL scheme (only http/https allowed)")
	}
	return nil
}

// runCommand executes yt-dlp and returns stdout bytes.
// Applies context deadline, output cap, and minimal environment.
func runCommand(ctx context.Context, opts CommandOptions) ([]byte, error) {
	if err := validateURL(opts.URL); err != nil {
		return nil, err
	}

	// Acquire process pool slot with timeout to limit concurrent yt-dlp processes.
	select {
	case ytdlpPool <- struct{}{}:
		defer func() { <-ytdlpPool }() // Release slot on exit
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(poolAcquireTimeout):
		return nil, extract.Upstream("yt-dlp: too many concurrent processes, try again later", nil)
	}

	binary, err := findBinary()
	if err != nil {
		return nil, err
	}

	args := buildArgs(opts)

	// Cookie file handling.
	if opts.CookieHeader != "" {
		cf, err := writeCookieFile(opts.URL, opts.CookieHeader)
		if err == nil {
			defer os.Remove(cf) // cleanup even on panic
			args = append(args, "--cookies", cf)
		}
	}

	// URL goes last after -- separator.
	args = append(args, "--", opts.URL)

	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = workspace.MinimalEnv()
	if runDir, err := workspace.Ensure("ytdlp-run"); err == nil {
		cmd.Dir = runDir // prevent stray files in project root
	}

	// Set platform-specific process attributes (e.g., process group on Windows).
	setProcAttr(cmd)

	// Use a limited reader for stdout to prevent unbounded memory usage.
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("ytdlp: stdout pipe: %w", err)
	}
	limitedReader := io.LimitReader(stdoutPipe, int64(maxOutputBytes))

	// Stderr is small (error messages only), use a buffer.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	// Start the command.
	if err := cmd.Start(); err != nil {
		return nil, classifyError(ctx, err, "")
	}

	out, readErr := io.ReadAll(limitedReader)

	// Wait for command to finish.
	waitErr := cmd.Wait()

	if readErr != nil {
		return nil, fmt.Errorf("ytdlp: reading stdout: %w", readErr)
	}
	if waitErr != nil {
		return nil, classifyError(ctx, waitErr, stderr.String())
	}

	return out, nil
}

// findBinary locates the yt-dlp executable (cached after first successful lookup).
func findBinary() (string, error) {
	// If already cached, return immediately.
	if ytdlpBinaryPath != "" {
		return ytdlpBinaryPath, nil
	}

	// Try to find the binary.
	var path string
	var err error

	// Check env override.
	if p := os.Getenv("YTDLP_PATH"); p != "" {
		if _, statErr := os.Stat(p); statErr == nil {
			path = p
		}
	}

	// PATH lookup if not found via env.
	if path == "" {
		for _, name := range []string{"yt-dlp", "yt-dlp.exe"} {
			if p, lookErr := exec.LookPath(name); lookErr == nil {
				path = p
				break
			}
		}
	}

	// If found, cache it.
	if path != "" {
		ytdlpBinaryOnce.Do(func() {
			ytdlpBinaryPath = path
		})
		return ytdlpBinaryPath, nil
	}

	// Not found â€” don't cache the failure, return error.
	err = fmt.Errorf("ytdlp: yt-dlp not found in PATH (install from https://github.com/yt-dlp/yt-dlp)")
	return "", err
}

// writeCookieFile writes a Netscape-format cookie file from a raw Cookie header.
// Returns the temp file path.
func writeCookieFile(rawURL, cookieHeader string) (string, error) {
	if len(cookieHeader) > maxCookieBytes {
		cookieHeader = cookieHeader[:maxCookieBytes]
		// Truncate at the last semicolon boundary to avoid splitting mid-value.
		if idx := strings.LastIndex(cookieHeader, ";"); idx > 0 {
			cookieHeader = cookieHeader[:idx]
		}
	}

	domain := domainFromURL(rawURL)

	dir := workspace.Dir("ytdlp-cookies")
	os.MkdirAll(dir, 0o700)

	f, err := os.CreateTemp(dir, "cookies-*.txt")
	if err != nil {
		return "", err
	}
	defer f.Close()

	// Netscape cookie file header.
	f.WriteString("# Netscape HTTP Cookie File\n")

	// Parse name=value pairs from raw header.
	cookieHeader = strings.ReplaceAll(cookieHeader, "\n", ";")
	for _, part := range strings.Split(cookieHeader, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		eq := strings.IndexByte(part, '=')
		if eq <= 0 {
			continue
		}
		name := strings.TrimSpace(part[:eq])
		value := strings.TrimSpace(part[eq+1:])
		name = strings.Map(func(r rune) rune {
			if r == '\t' || r == '\n' || r == '\r' {
				return -1
			}
			return r
		}, name)
		value = strings.Map(func(r rune) rune {
			if r == '\t' || r == '\n' || r == '\r' {
				return -1
			}
			return r
		}, value)
		if name == "" {
			continue
		}
		// domain \t flag \t path \t secure \t expiry \t name \t value
		fmt.Fprintf(f, ".%s\tTRUE\t/\tTRUE\t0\t%s\t%s\n", domain, name, value)
	}

	os.Chmod(f.Name(), 0o600)
	return f.Name(), nil
}

// domainFromURL extracts the base domain from a URL (strips www.).
func domainFromURL(rawURL string) string {
	start := strings.Index(rawURL, "://")
	if start < 0 {
		return "unknown.com"
	}
	host := rawURL[start+3:]
	if i := strings.IndexByte(host, '/'); i >= 0 {
		host = host[:i]
	}
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	host = strings.TrimPrefix(host, "www.")
	return host
}

// Available reports whether yt-dlp is installed and accessible.
func Available() bool {
	_, err := findBinary()
	return err == nil
}

// BinaryPath returns the resolved yt-dlp path, or empty if not found.
func BinaryPath() string {
	p, err := findBinary()
	if err != nil || p == "" {
		return ""
	}
	return filepath.Base(p)
}
