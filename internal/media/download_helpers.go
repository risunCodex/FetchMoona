package media

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"fetchmoona/internal/storage"
)

func sanitizeHeaderValue(value string) string {
	clean := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == 0 {
			return -1
		}
		return r
	}, value)
	return strings.TrimSpace(clean)
}

func sanitizeHeaderToken(value string) string {
	clean := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == 0 || r == ':' {
			return -1
		}
		return r
	}, value)
	return strings.TrimSpace(clean)
}

func scanYTDLPProgress(reader io.Reader, update func(storage.JobUpdate)) {
	if update == nil || reader == nil {
		return
	}
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "download:[download]") {
			progress := strings.TrimPrefix(line, "download:[download]")
			update(storage.JobUpdate{Message: strings.TrimSpace(progress)})
		}
	}
}

func resolveDownloadedFile(dir string, expected string) (string, os.FileInfo, error) {
	if info, err := os.Stat(expected); err == nil {
		return expected, info, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil {
			continue
		}
		return path, info, nil
	}
	return "", nil, fmt.Errorf("yt-dlp output missing")
}
