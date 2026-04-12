package runtimepaths

import (
	"os"
	"path/filepath"
	"strings"
)

func Root() string {
	if value := strings.TrimSpace(os.Getenv("FETCHMOONA_RUNTIME_DIR")); value != "" {
		return value
	}
	if cwd, err := os.Getwd(); err == nil && strings.TrimSpace(cwd) != "" {
		return filepath.Join(cwd, ".fetchmoona-runtime")
	}
	return filepath.Join(os.TempDir(), "fetchmoona")
}

func Subdir(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return Root()
	}
	return filepath.Join(Root(), name)
}

func EnsureSubdir(name string) (string, error) {
	dir := Subdir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}
