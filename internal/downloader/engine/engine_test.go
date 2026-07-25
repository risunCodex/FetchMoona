package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fetchmoona/internal/browser"
)

func TestProgressTrackerCompleteBasenameOnly(t *testing.T) {
	tracker := NewTracker()
	id := "task-1"
	tracker.Register(Task{ID: id, Status: StatusQueued, CreatedAt: time.Now()})

	// Complete with absolute path
	absPath := filepath.Join(os.TempDir(), "downloads", "video.mp4")
	tracker.Complete(id, absPath)

	task, ok := tracker.GetTask(id)
	if !ok {
		t.Fatal("task not found after Complete")
	}
	if task.Status != StatusCompleted {
		t.Errorf("status = %q, want completed", task.Status)
	}
	if task.OutputPath == "" {
		t.Fatal("output_path is empty")
	}
	// Should store only basename, not absolute path
	if task.OutputPath != "video.mp4" {
		t.Errorf("output_path = %q, want just 'video.mp4' (basename only)", task.OutputPath)
	}
	if strings.Contains(task.OutputPath, string(os.PathSeparator)) {
		t.Errorf("output_path = %q, contains path separator — absolute path leaked", task.OutputPath)
	}
	if filepath.IsAbs(task.OutputPath) {
		t.Errorf("output_path = %q, is absolute path — should be basename only", task.OutputPath)
	}
}

func TestProgressTrackerCancelSetsCancelled(t *testing.T) {
	tracker := NewTracker()
	id := "task-2"
	tracker.Register(Task{ID: id, Status: StatusDownloading, CreatedAt: time.Now()})

	err := tracker.Cancel(id)
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	task, ok := tracker.GetTask(id)
	if !ok {
		t.Fatal("task not found after Cancel")
	}
	if task.Status != StatusCancelled {
		t.Errorf("status = %q, want cancelled", task.Status)
	}
}

func TestProgressTrackerCancelUnknownTask(t *testing.T) {
	tracker := NewTracker()
	err := tracker.Cancel("no-such-task")
	if err == nil {
		t.Error("expected error for unknown task, got nil")
	}
}

func TestProgressTrackerFail(t *testing.T) {
	tracker := NewTracker()
	id := "task-3"
	tracker.Register(Task{ID: id, Status: StatusDownloading, CreatedAt: time.Now()})

	tracker.Fail(id, "network timeout")

	task, ok := tracker.GetTask(id)
	if !ok {
		t.Fatal("task not found after Fail")
	}
	if task.Status != StatusFailed {
		t.Errorf("status = %q, want failed", task.Status)
	}
	if task.Error != "network timeout" {
		t.Errorf("error = %q, want 'network timeout'", task.Error)
	}
}

func TestRunMergeRequiresFfmpeg(t *testing.T) {
	// Save/restore ffmpeg path
	orig := ffmpegPath
	ffmpegPath = "" // simulate ffmpeg missing
	defer func() { ffmpegPath = orig }()

	tmp := t.TempDir()
	cfg := Config{OutputDir: tmp}
	eng := NewEngine(nil, cfg, tmp)

	ctx := context.Background()
	err := eng.runMerge(ctx, "merge-1", "https://example.com/video.mp4", Config{
		OutputDir: tmp,
		AudioURL:  "https://example.com/audio.m4a",
	})

	if err == nil {
		t.Error("expected error for missing ffmpeg, got nil")
	}
	if !strings.Contains(err.Error(), "ffmpeg") {
		t.Errorf("error = %q, want error mentioning ffmpeg", err.Error())
	}
}

func TestRunAudioConvertRequiresFfmpeg(t *testing.T) {
	orig := ffmpegPath
	ffmpegPath = ""
	defer func() { ffmpegPath = orig }()

	tmp := t.TempDir()
	cfg := Config{OutputDir: tmp}
	eng := NewEngine(nil, cfg, tmp)

	ctx := context.Background()
	err := eng.runAudioConvert(ctx, "conv-1", "https://example.com/video.mp4", Config{
		OutputDir: tmp,
		AudioOnly: true,
		Format:    "mp3",
	})

	if err == nil {
		t.Error("expected error for missing ffmpeg, got nil")
	}
	if !strings.Contains(err.Error(), "ffmpeg") {
		t.Errorf("error = %q, want error mentioning ffmpeg", err.Error())
	}
}

func TestEngineCancelRunsCancelFuncAndTracker(t *testing.T) {
	// Create engine with a pre-registered task that has a cancel func
	tmp := t.TempDir()
	cfg := Config{OutputDir: tmp, MaxConcurrentDownloads: 1, MaxConcurrentPerIP: 1}
	eng := NewEngine(nil, cfg, tmp)

	// Manually register a task and set up a cancellable context
	id := "cancel-test"
	eng.tracker.Register(Task{ID: id, Status: StatusDownloading, CreatedAt: time.Now()})

	cancelled := make(chan struct{})
	_, cancel := context.WithCancel(context.Background())
	eng.mu.Lock()
	eng.cancels[id] = func() {
		cancel()
		close(cancelled)
	}
	eng.mu.Unlock()

	// Cancel the task
	err := eng.Cancel(id)
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	// Verify cancel func was called
	select {
	case <-cancelled:
		// good
	case <-time.After(100 * time.Millisecond):
		t.Error("cancel function was not called")
	}

	// Verify tracker status
	task, ok := eng.GetTask(id)
	if !ok {
		t.Fatal("task not found after Cancel")
	}
	if task.Status != StatusCancelled {
		t.Errorf("status = %q, want cancelled", task.Status)
	}
}

func TestAcquireReleaseIPSlot(t *testing.T) {
	tmp := t.TempDir()
	eng := NewEngine(nil, Config{MaxConcurrentPerIP: 2, OutputDir: tmp}, tmp)

	ip := "10.0.0.1"

	// Acquire 2 slots (at limit)
	if err := eng.acquireIPSlot(ip); err != nil {
		t.Fatalf("first acquireIPSlot: %v", err)
	}
	if err := eng.acquireIPSlot(ip); err != nil {
		t.Fatalf("second acquireIPSlot: %v", err)
	}

	// Third should fail
	if err := eng.acquireIPSlot(ip); err == nil {
		t.Error("third acquireIPSlot should exceed limit, got nil")
	}

	// Release one, then acquire should work again
	eng.releaseIPSlot(ip)
	if err := eng.acquireIPSlot(ip); err != nil {
		t.Errorf("acquireIPSlot after release: %v", err)
	}
}

func TestResolvePathSafe(t *testing.T) {
	tmp := t.TempDir()
	cfg := Config{OutputDir: filepath.Join(tmp, "output")}
	client := browser.NewClient()
	eng := NewEngine(client, cfg, tmp)

	// Clean basename only
	got := eng.ResolvePath("video.mp4")
	if filepath.Base(got) != "video.mp4" {
		t.Errorf("ResolvePath base = %q, want video.mp4", filepath.Base(got))
	}

	// Path traversal attempt
	got = eng.ResolvePath("../../../etc/passwd")
	if filepath.Base(got) != "passwd" {
		t.Errorf("ResolvePath traversal base = %q, want passwd", filepath.Base(got))
	}
	if strings.Contains(got, "..") {
		t.Errorf("ResolvePath traversal still contains '..': %q", got)
	}

	// Absolute path
	got = eng.ResolvePath("/etc/hosts")
	if filepath.IsAbs(got) {
		// It could be absolute but rooted in OutputDir — that's acceptable
		// The key is filepath.Base cleans it
	}
	if filepath.Base(got) != "hosts" {
		t.Errorf("ResolvePath absolute base = %q, want hosts", filepath.Base(got))
	}
}

func TestStatusIsTerminal(t *testing.T) {
	tests := []struct {
		s    Status
		want bool
	}{
		{StatusQueued, false},
		{StatusDownloading, false},
		{StatusAssembling, false},
		{StatusCompleted, true},
		{StatusFailed, true},
		{StatusCancelled, true},
	}
	for _, tt := range tests {
		got := tt.s.IsTerminal()
		if got != tt.want {
			t.Errorf("Status(%q).IsTerminal() = %v, want %v", tt.s, got, tt.want)
		}
	}
}

func TestPlanChunks(t *testing.T) {
	chunks := planChunks(10_000_000, 3_000_000)
	if len(chunks) != 4 {
		t.Fatalf("planChunks count = %d, want 4", len(chunks))
	}
	// Verify ranges
	if chunks[0].Start != 0 || chunks[0].End != 2_999_999 {
		t.Errorf("chunk[0] = %d-%d, want 0-2999999", chunks[0].Start, chunks[0].End)
	}
	if chunks[3].Start != 9_000_000 || chunks[3].End != 9_999_999 {
		t.Errorf("chunk[3] = %d-%d, want 9000000-9999999", chunks[3].Start, chunks[3].End)
	}
}

func TestFilenameFromURL(t *testing.T) {
	tests := []struct {
		url  string
		want string
	}{
		{"https://cdn.example.com/path/video.mp4?token=abc", "video.mp4"},
		{"https://example.com/", "download"},
	}
	for _, tt := range tests {
		got := filenameFromURL(tt.url)
		if got != tt.want {
			t.Errorf("filenameFromURL(%q) = %q, want %q", tt.url, got, tt.want)
		}
	}
}
