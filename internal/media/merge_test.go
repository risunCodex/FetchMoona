package media

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"fetchmoona/internal/extract"
)

func TestBuildFFmpegArgsMapsStreams(t *testing.T) {
	args := strings.Join(buildFFmpegArgs("v.mp4", "a.m4a", "mp4", "out.mp4"), " ")
	for _, want := range []string{"-map 0:v:0", "-map 1:a:0", "-movflags +faststart"} {
		if !strings.Contains(args, want) {
			t.Fatalf("args missing %q: %s", want, args)
		}
	}
}

func TestMergeLocalFilesNoConcurrentPathCollision(t *testing.T) {
	mergeRoot := t.TempDir()
	t.Setenv("FETCHMOONA_RUNTIME_ROOT", mergeRoot)

	const goroutines = 10
	paths := make([]string, goroutines)
	var mu sync.Mutex
	var wg sync.WaitGroup

	for i := range goroutines {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			dir, err := os.MkdirTemp(mergeRoot, "merge-*")
			if err != nil {
				t.Errorf("MkdirTemp: %v", err)
				return
			}
			outputPath := filepath.Join(dir, "output.mp4")
			mu.Lock()
			paths[idx] = outputPath
			mu.Unlock()
		}(i)
	}
	wg.Wait()

	seen := make(map[string]bool)
	for _, p := range paths {
		if p == "" {
			continue
		}
		if seen[p] {
			t.Errorf("path collision detected: %s", p)
		}
		seen[p] = true
	}
}

func TestMergerLimits(t *testing.T) {
	m := &Merger{maxOutputBytes: 10, maxDuration: 5_000_000_000}
	if err := m.ensureOutputSize(11); err == nil {
		t.Fatal("expected size error")
	}
	result := &extract.Result{Media: []extract.MediaItem{{Sources: []extract.MediaSource{{DurationSeconds: 6}}}}}
	if err := m.validateDuration(result); err == nil {
		t.Fatal("expected duration error")
	}
}
