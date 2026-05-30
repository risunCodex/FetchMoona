package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// rootVal stores the base temp directory for all ephemeral data (atomic for concurrent access).
// Override with FETCHMOONA_TEMP_DIR env var.
var rootVal atomic.Value

func init() {
	if dir := os.Getenv("FETCHMOONA_TEMP_DIR"); dir != "" {
		rootVal.Store(dir)
	} else {
		rootVal.Store(filepath.Join(os.TempDir(), "fetchmoona"))
	}
}

// Root returns the base workspace directory.
func Root() string { return rootVal.Load().(string) }

// SetRoot overrides the workspace root (for testing).
func SetRoot(dir string) { rootVal.Store(dir) }

// Dir returns a named subdirectory under the workspace root.
// Does not create it — use Ensure() for that.
func Dir(name string) string {
	return filepath.Join(Root(), name)
}

// Ensure creates a named subdirectory under the workspace root and returns its path.
func Ensure(name string) (string, error) {
	dir := filepath.Join(Root(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// EnsureRoot creates the workspace root directory if it doesn't exist.
func EnsureRoot() error {
	return os.MkdirAll(Root(), 0o755)
}

// TempFile creates a temporary file in the workspace root with the given pattern.
func TempFile(pattern string) (*os.File, error) {
	if err := EnsureRoot(); err != nil {
		return nil, err
	}
	return os.CreateTemp(Root(), pattern)
}

// TempDir creates a temporary directory in the workspace root with the given pattern.
func TempDir(pattern string) (string, error) {
	if err := EnsureRoot(); err != nil {
		return "", err
	}
	return os.MkdirTemp(Root(), pattern)
}

// Cleanup removes orphaned artifacts from the workspace root.
// Targets: .dl_* directories, *.part files, *.part.tmp files.
// Returns the number of items removed.
func Cleanup() (int, error) {
	root := Root()
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if shouldClean(name) {
			if err := os.RemoveAll(filepath.Join(root, name)); err == nil {
				removed++
			}
		}
	}
	return removed, nil
}

// CleanupOlderThan removes entries in a subdirectory that are older than maxAge.
func CleanupOlderThan(subdir string, maxAge time.Duration) (int, error) {
	dir := filepath.Join(Root(), subdir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err == nil {
				removed++
			}
		}
	}
	return removed, nil
}

// shouldClean reports whether a filename looks like an orphaned artifact.
func shouldClean(name string) bool {
	return strings.HasPrefix(name, ".dl_") ||
		strings.HasSuffix(name, ".part") ||
		strings.HasSuffix(name, ".part.tmp") ||
		strings.HasPrefix(name, "merge_") ||
		strings.HasPrefix(name, "convert_")
}

// MinimalEnv returns a minimal set of environment variables for subprocess execution.
// Ensures PATH and platform-specific vars are available for ffmpeg/ffprobe/yt-dlp.
// On Windows, USERPROFILE/APPDATA/LOCALAPPDATA are required so Python's
// os.path.expanduser("~") resolves correctly (prevents literal "~" directories).
func MinimalEnv() []string {
	env := []string{}
	for _, key := range []string{
		"PATH", "SYSTEMROOT", "TEMP", "TMP",
		"HOME", "USER",
		"USERPROFILE", "APPDATA", "LOCALAPPDATA", // Windows home dirs for Python
	} {
		if v := os.Getenv(key); v != "" {
			env = append(env, key+"="+v)
		}
	}
	return env
}
