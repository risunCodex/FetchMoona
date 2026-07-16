package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DiskSpaceChecker checks available disk space on a given path
type DiskSpaceChecker interface {
	GetAvailableSpace(path string) (int64, error)
}

// DefaultDiskSpaceChecker implements cross-platform disk space checking
type DefaultDiskSpaceChecker struct{}

// GetAvailableSpace returns the number of available bytes on the filesystem containing the given path
// Platform-specific implementation is in disk_windows.go and disk_unix.go
func (d *DefaultDiskSpaceChecker) GetAvailableSpace(path string) (int64, error) {
	return availableBytes(path)
}

// FormatBytes formats bytes into human-readable format
func FormatBytes(bytes uint64) string {
	const (
		KB = 1024
		MB = KB * 1024
		GB = MB * 1024
		TB = GB * 1024
	)

	switch {
	case bytes >= TB:
		return fmt.Sprintf("%.2f TB", float64(bytes)/float64(TB))
	case bytes >= GB:
		return fmt.Sprintf("%.2f GB", float64(bytes)/float64(GB))
	case bytes >= MB:
		return fmt.Sprintf("%.2f MB", float64(bytes)/float64(MB))
	case bytes >= KB:
		return fmt.Sprintf("%.2f KB", float64(bytes)/float64(KB))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

// GBToBytes converts gigabytes to bytes
func GBToBytes(gb int) uint64 {
	return uint64(gb) * 1024 * 1024 * 1024
}

// ArtifactRoot returns the injected base directory for engine artifacts.
func (e *Engine) ArtifactRoot() string { return e.artifactRoot }

// ArtifactDir resolves a named directory beneath the artifact root.
func (e *Engine) ArtifactDir(name string) string { return filepath.Join(e.artifactRoot, name) }

// EnsureArtifactDir creates and returns a named artifact directory.
func (e *Engine) EnsureArtifactDir(name string) (string, error) {
	dir := e.ArtifactDir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// TempDir creates a temporary directory beneath the injected artifact root.
func (e *Engine) TempDir(pattern string) (string, error) {
	if err := os.MkdirAll(e.artifactRoot, 0o755); err != nil {
		return "", err
	}
	return os.MkdirTemp(e.artifactRoot, pattern)
}

// TempFile creates a temporary file beneath the injected artifact root.
func (e *Engine) TempFile(pattern string) (*os.File, error) {
	if err := os.MkdirAll(e.artifactRoot, 0o755); err != nil {
		return nil, err
	}
	return os.CreateTemp(e.artifactRoot, pattern)
}

// Cleanup removes orphaned transfer and transform artifacts from the artifact root.
func (e *Engine) Cleanup() (int, error) { return cleanupArtifacts(e.artifactRoot) }

// CleanupOlderThan removes entries in one artifact subdirectory older than maxAge.
func (e *Engine) CleanupOlderThan(subdir string, maxAge time.Duration) (int, error) {
	dir := e.ArtifactDir(subdir)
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
		if info.ModTime().Before(cutoff) && os.RemoveAll(filepath.Join(dir, entry.Name())) == nil {
			removed++
		}
	}
	return removed, nil
}

func cleanupArtifacts(root string) (int, error) {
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
		if strings.HasPrefix(name, ".dl_") || strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".part.tmp") || strings.HasPrefix(name, "merge_") || strings.HasPrefix(name, "convert_") {
			if os.RemoveAll(filepath.Join(root, name)) == nil {
				removed++
			}
		}
	}
	return removed, nil
}

func minimalEnv() []string {
	env := []string{}
	for _, key := range []string{"PATH", "SYSTEMROOT", "TEMP", "TMP", "HOME", "USER", "USERPROFILE", "APPDATA", "LOCALAPPDATA"} {
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		}
	}
	return env
}
