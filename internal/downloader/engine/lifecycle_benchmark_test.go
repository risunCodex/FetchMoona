package engine

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func BenchmarkDiskAdmission(b *testing.B) {
	eng := NewEngine(nil, Config{OutputDir: b.TempDir()}, b.TempDir())
	eng.SetDiskSpaceChecker(fixedDiskSpace(64 * 1024 * 1024 * 1024))
	b.ReportAllocs()
	for b.Loop() {
		if err := eng.checkDiskAdmission(eng.config.OutputDir, 5, 256*1024*1024); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTrackerContention(b *testing.B) {
	tracker := NewTracker()
	tracker.Register(Task{ID: "task", Status: StatusDownloading, CreatedAt: time.Now()})
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		var downloaded int64
		for pb.Next() {
			downloaded++
			tracker.Update("task", downloaded, 1)
		}
	})
}

func BenchmarkChunkAssembly(b *testing.B) {
	payload := bytes.Repeat([]byte("x"), 64*1024)
	root := b.TempDir()
	chunks := planChunks(int64(len(payload)*4), int64(len(payload)))
	for i := range chunks {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("chunk_%04d", i)), payload, 0o600); err != nil {
			b.Fatal(err)
		}
	}
	b.SetBytes(int64(len(payload) * len(chunks)))
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		output := filepath.Join(root, fmt.Sprintf("assembled-%d.bin", i))
		if _, err := assembleChunks(root, len(chunks), output, chunks...); err != nil {
			b.Fatal(err)
		}
		if err := os.Remove(output); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCleanupBatch(b *testing.B) {
	root := b.TempDir()
	eng := NewEngine(nil, Config{OutputDir: root}, root)
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		name := filepath.Join(root, fmt.Sprintf(".dl_%d", i))
		if err := os.Mkdir(name, 0o755); err != nil {
			b.Fatal(err)
		}
		if _, err := eng.CleanupBatch(1); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCancellation(b *testing.B) {
	root := b.TempDir()
	eng := NewEngine(nil, Config{OutputDir: root}, root)
	before := runtime.NumGoroutine()
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		id := fmt.Sprintf("cancel-%d", i)
		ctx, cancel := context.WithCancel(context.Background())
		eng.tracker.Register(Task{ID: id, Status: StatusDownloading, CreatedAt: time.Now()})
		eng.mu.Lock()
		eng.cancels[id] = cancel
		eng.mu.Unlock()
		if err := eng.Cancel(id); err != nil {
			b.Fatal(err)
		}
		if ctx.Err() == nil {
			b.Fatal("cancel function did not terminate context")
		}
	}
	b.ReportMetric(float64(runtime.NumGoroutine()-before), "goroutines")
}
