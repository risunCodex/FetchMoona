package media

import (
	"strings"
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
