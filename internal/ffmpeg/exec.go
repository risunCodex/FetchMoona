package ffmpeg

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"fetchmoona/internal/workspace"
)

// Binary paths — resolved once at init or overridden via env.
var (
	ffmpegPath  string
	ffprobePath string
)

func init() {
	ffmpegPath = findBinary("FFMPEG_PATH", "ffmpeg")
	ffprobePath = findBinary("FFPROBE_PATH", "ffprobe")
}

// Available reports whether ffmpeg is found on the system.
func Available() bool { return ffmpegPath != "" }

// ProbeAvailable reports whether ffprobe is found on the system.
func ProbeAvailable() bool { return ffprobePath != "" }

// FFmpegPath returns the resolved ffmpeg binary path.
func FFmpegPath() string { return ffmpegPath }

// FFprobePath returns the resolved ffprobe binary path.
func FFprobePath() string { return ffprobePath }

// Run executes ffmpeg with the given arguments and returns combined output.
// The context controls cancellation/timeout.
func Run(ctx context.Context, args ...string) (string, error) {
	if ffmpegPath == "" {
		return "", fmt.Errorf("ffmpeg binary not found in PATH or FFMPEG_PATH env")
	}
	return runCmd(ctx, ffmpegPath, args...)
}

// RunProbe executes ffprobe with the given arguments and returns combined output.
func RunProbe(ctx context.Context, args ...string) (string, error) {
	if ffprobePath == "" {
		return "", fmt.Errorf("ffprobe binary not found in PATH or FFPROBE_PATH env")
	}
	return runCmd(ctx, ffprobePath, args...)
}

// runCmd executes a command with minimal env and captures output.
func runCmd(ctx context.Context, binary string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = workspace.MinimalEnv()

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	setupProcessGroup(cmd)

	err := cmd.Run()
	output := stdout.String() + stderr.String()

	if err != nil {
		if ctx.Err() != nil {
			return output, fmt.Errorf("cancelled: %w", ctx.Err())
		}
		return output, fmt.Errorf("exit %v: %s", err, truncate(output, 500))
	}
	return output, nil
}

// findBinary resolves a binary path: env override → PATH lookup.
func findBinary(envKey, name string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	// Check env override
	if envKey != "" {
		if p, ok := lookupEnv(envKey); ok && p != "" {
			return p
		}
	}
	// PATH lookup
	if p, err := exec.LookPath(strings.TrimSuffix(name, ".exe")); err == nil {
		return p
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}

func lookupEnv(key string) (string, bool) {
	return os.LookupEnv(key)
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// dangerousPrefixes are ffmpeg protocol prefixes that could be abused for path injection.
var dangerousPrefixes = []string{
	"concat:", "http://", "https://", "ftp://",
	"pipe:", "data:", "crypto:", "tcp:", "udp:", "tls:",
}

// validatePath rejects paths containing ffmpeg protocol prefixes to prevent injection.
func validatePath(path string) error {
	lower := strings.ToLower(path)
	for _, prefix := range dangerousPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return fmt.Errorf("ffmpeg: path contains dangerous protocol prefix %q", prefix)
		}
	}
	return nil
}
