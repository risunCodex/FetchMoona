package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func registerShutdownChild(t *testing.T, eng *Engine, id string, status Status) <-chan struct{} {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	eng.tracker.Register(Task{ID: id, Status: status, CreatedAt: time.Now()})
	eng.mu.Lock()
	eng.cancels[id] = cancel
	eng.wg.Add(1)
	eng.mu.Unlock()
	go func() {
		defer eng.wg.Done()
		defer close(done)
		<-ctx.Done()
		eng.mu.Lock()
		delete(eng.cancels, id)
		eng.mu.Unlock()
	}()
	return done
}

func TestShutdownCancelsChildrenClosesSubscribersAndCleansTemps(t *testing.T) {
	root := t.TempDir()
	eng := NewEngine(nil, Config{OutputDir: root, PartialFileTTL: time.Hour}, root)
	queuedDone := registerShutdownChild(t, eng, "queued", StatusQueued)
	transferDone := registerShutdownChild(t, eng, "transfer", StatusDownloading)
	assemblyDone := registerShutdownChild(t, eng, "assembly", StatusAssembling)

	sub, err := eng.Tracker().Subscribe("transfer")
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	tempDir := filepath.Join(root, ".dl_shutdown")
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tempDir, "part"), []byte("partial"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := eng.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	for name, done := range map[string]<-chan struct{}{"queued": queuedDone, "transfer": transferDone, "assembly": assemblyDone} {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatalf("%s child did not terminate", name)
		}
	}
	select {
	case <-sub.Done():
	default:
		t.Fatal("subscriber remained open after shutdown")
	}
	for _, id := range []string{"queued", "transfer", "assembly"} {
		task, ok := eng.GetTask(id)
		if !ok || task.Status != StatusCancelled {
			t.Fatalf("task %s = %#v, %v; want cancelled", id, task, ok)
		}
	}
	if _, err := os.Stat(tempDir); !os.IsNotExist(err) {
		t.Fatalf("temporary artifact survived shutdown: %v", err)
	}
	if _, err := eng.Start(context.Background(), "https://example.com/file", Config{}, "", "owner"); !errors.Is(err, ErrShuttingDown) {
		t.Fatalf("Start after shutdown error = %v, want ErrShuttingDown", err)
	}
}

func TestShutdownHonorsDeadlineForStuckChild(t *testing.T) {
	root := t.TempDir()
	eng := NewEngine(nil, Config{OutputDir: root}, root)
	eng.wg.Add(1)
	release := make(chan struct{})
	go func() {
		defer eng.wg.Done()
		<-release
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := eng.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		close(release)
		t.Fatalf("Shutdown error = %v, want deadline exceeded", err)
	}
	close(release)
}

func TestShutdownPreservesLeasedServingArtifact(t *testing.T) {
	root := t.TempDir()
	eng := NewEngine(nil, Config{OutputDir: root}, root)
	part := filepath.Join(root, "served.part")
	if err := os.WriteFile(part, []byte("streaming"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := eng.AcquireLease(part); err != nil {
		t.Fatalf("AcquireLease: %v", err)
	}
	if err := eng.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if _, err := os.Stat(part); err != nil {
		t.Fatalf("leased serving artifact removed during shutdown: %v", err)
	}
	eng.ReleaseLease(part)
	if removed, err := eng.Cleanup(); err != nil || removed != 1 {
		t.Fatalf("Cleanup after release = %d, %v; want 1, nil", removed, err)
	}
}
