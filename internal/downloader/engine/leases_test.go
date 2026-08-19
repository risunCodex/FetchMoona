package engine

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

// makeTempArtifact creates root + a single file beneath it and returns the
// canonical absolute paths.
func makeTempArtifact(t *testing.T) (root, file string) {
	t.Helper()
	root = t.TempDir()
	file = filepath.Join(root, "video.mp4")
	if err := os.WriteFile(file, []byte("hello artifact"), 0o600); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	return root, file
}

func TestLeaseRegistryAcquireReleaseRoundtrip(t *testing.T) {
	root, file := makeTempArtifact(t)
	reg := NewLeaseRegistry(root, 8)

	canonical, err := reg.Acquire(file)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if canonical == "" {
		t.Fatal("Acquire returned empty canonical path")
	}
	if !reg.Leased(file) {
		t.Fatal("Leased() reported false after Acquire")
	}
	if got := reg.LeaseCount(); got != 1 {
		t.Errorf("LeaseCount = %d, want 1", got)
	}

	gotPath, count := reg.Release(file)
	if count != 0 {
		t.Errorf("Release counter = %d, want 0", count)
	}
	if gotPath != canonical {
		t.Errorf("Release canonical = %q, want %q", gotPath, canonical)
	}
	if reg.Leased(file) {
		t.Error("Leased() reported true after final Release")
	}
}

func TestLeaseRegistryRefcount(t *testing.T) {
	root, file := makeTempArtifact(t)
	reg := NewLeaseRegistry(root, 8)

	if _, err := reg.Acquire(file); err != nil {
		t.Fatalf("first Acquire: %v", err)
	}
	if _, err := reg.Acquire(file); err != nil {
		t.Fatalf("second Acquire: %v", err)
	}
	if got := reg.LeaseCount(); got != 1 {
		t.Errorf("LeaseCount after 2 acquires on same path = %d, want 1", got)
	}

	if _, count := reg.Release(file); count != 1 {
		t.Errorf("Release count = %d, want 1", count)
	}
	if !reg.Leased(file) {
		t.Error("Leased() false while refcount > 0")
	}
	if _, count := reg.Release(file); count != 0 {
		t.Errorf("Release count = %d, want 0", count)
	}
}

func TestLeaseRegistryReleaseUnknownIsNoop(t *testing.T) {
	root, _ := makeTempArtifact(t)
	reg := NewLeaseRegistry(root, 8)

	gotPath, count := reg.Release(filepath.Join(root, "never-leased.mp4"))
	if count != 0 {
		t.Errorf("Release unknown count = %d, want 0", count)
	}
	if gotPath == "" {
		t.Error("Release unknown returned empty canonical path")
	}
}

func TestLeaseRegistryRejectsEmptyPath(t *testing.T) {
	root, _ := makeTempArtifact(t)
	reg := NewLeaseRegistry(root, 8)
	if _, err := reg.Acquire(""); !errors.Is(err, ErrLeasePathInvalid) {
		t.Errorf("Acquire(\"\") err = %v, want ErrLeasePathInvalid", err)
	}
}

func TestLeaseRegistryRejectsRelativePath(t *testing.T) {
	root, _ := makeTempArtifact(t)
	reg := NewLeaseRegistry(root, 8)
	if _, err := reg.Acquire("video.mp4"); !errors.Is(err, ErrLeasePathInvalid) {
		t.Errorf("Acquire(relative) err = %v, want ErrLeasePathInvalid", err)
	}
}

func TestLeaseRegistryRejectsTraversal(t *testing.T) {
	root, _ := makeTempArtifact(t)
	reg := NewLeaseRegistry(root, 8)
	bad := filepath.Join(root, "..", "..", "etc", "passwd")
	if _, err := reg.Acquire(bad); !errors.Is(err, ErrLeasePathInvalid) {
		t.Errorf("Acquire(traversal) err = %v, want ErrLeasePathInvalid", err)
	}
}

func TestLeaseRegistryRejectsPathOutsideRoot(t *testing.T) {
	root, _ := makeTempArtifact(t)
	reg := NewLeaseRegistry(root, 8)

	// Other absolute path on a different temp dir must be rejected.
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "video.mp4")
	if err := os.WriteFile(outsideFile, []byte("x"), 0o600); err != nil {
		t.Fatalf("write outside artifact: %v", err)
	}
	if _, err := reg.Acquire(outsideFile); !errors.Is(err, ErrLeasePathInvalid) {
		t.Errorf("Acquire(outside) err = %v, want ErrLeasePathInvalid", err)
	}
}

func TestLeaseRegistryAcceptsNestedPath(t *testing.T) {
	root, _ := makeTempArtifact(t)
	reg := NewLeaseRegistry(root, 8)
	nested := filepath.Join(root, "subdir", "deep", "artifact.mp4")
	if _, err := reg.Acquire(nested); err != nil {
		t.Errorf("Acquire(nested) err = %v, want nil", err)
	}
}

func TestLeaseRegistryCapacityEvictsOldest(t *testing.T) {
	root := t.TempDir()
	reg := NewLeaseRegistry(root, 2)

	a := filepath.Join(root, "a.mp4")
	b := filepath.Join(root, "b.mp4")
	c := filepath.Join(root, "c.mp4")
	for _, p := range []string{a, b, c} {
		if _, err := reg.Acquire(p); err != nil {
			t.Fatalf("Acquire %s: %v", p, err)
		}
	}
	if reg.Leased(a) {
		t.Error("oldest entry (a) should have been evicted")
	}
	if !reg.Leased(b) || !reg.Leased(c) {
		t.Error("newest entries should still be leased")
	}
	if got := reg.LeaseCount(); got != 2 {
		t.Errorf("LeaseCount = %d, want 2", got)
	}
}

func TestLeaseRegistryClose(t *testing.T) {
	root, file := makeTempArtifact(t)
	reg := NewLeaseRegistry(root, 8)
	if _, err := reg.Acquire(file); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	reg.Close()
	if got := reg.LeaseCount(); got != 0 {
		t.Errorf("LeaseCount after Close = %d, want 0", got)
	}
	if reg.Leased(file) {
		t.Error("Leased() true after Close")
	}
}

// TestCleanupSkipsLeasedArtifact locks the serve-vs-cleanup invariant for
// the contract: while a path is leased, Cleanup must not delete it. The
// orphan workspace sibling (a different path) may still be reaped because
// the lease is per-path. TestCleanupSkipsLeasedOrphan covers the case where
// the orphan itself is the leased path.
func TestCleanupSkipsLeasedArtifact(t *testing.T) {
	root, file := makeTempArtifact(t)
	eng := NewEngine(nil, Config{OutputDir: root, PartialFileTTL: 5 * time.Minute}, root)

	// Drop an unrelated orphan sibling. The lease below is on the served
	// artifact, so this .part file remains eligible for reaping.
	part := filepath.Join(root, "other.mp4.part")
	if err := os.WriteFile(part, []byte("stale partial"), 0o600); err != nil {
		t.Fatalf("write part: %v", err)
	}

	// Acquire a lease on the served artifact.
	if _, err := eng.AcquireLease(file); err != nil {
		t.Fatalf("AcquireLease: %v", err)
	}

	removed, err := eng.Cleanup()
	if err != nil {
		t.Fatalf("Cleanup while leased: %v", err)
	}
	// The .part sibling is reaped because it is not leased. The served
	// file (which Cleanup never reaps in any case) is preserved.
	if removed != 1 {
		t.Errorf("Cleanup removed %d entries, want 1 (.part sibling)", removed)
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("artifact missing after Cleanup while leased: %v", err)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Errorf("expected .part sibling reaped, stat err = %v", err)
	}

	// Release; a second Cleanup pass must not invent new removals.
	eng.ReleaseLease(file)
	removed, err = eng.Cleanup()
	if err != nil {
		t.Fatalf("Cleanup after release: %v", err)
	}
	if removed != 0 {
		t.Errorf("Cleanup after release removed %d entries, want 0", removed)
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("artifact disappeared after Cleanup: %v", err)
	}
}

// TestCleanupSkipsLeasedOrphan covers the deeper race: the orphan workspace
// itself holds the lease. Cleanup must leave it alone.
func TestCleanupSkipsLeasedOrphan(t *testing.T) {
	root := t.TempDir()
	eng := NewEngine(nil, Config{OutputDir: root, PartialFileTTL: 5 * time.Minute}, root)

	orphan := filepath.Join(root, ".dl_abcd1234")
	if err := os.MkdirAll(orphan, 0o755); err != nil {
		t.Fatalf("mkdir orphan: %v", err)
	}
	if err := os.WriteFile(filepath.Join(orphan, "chunk_0000"), []byte("bytes"), 0o600); err != nil {
		t.Fatalf("write chunk: %v", err)
	}

	if _, err := eng.AcquireLease(orphan); err != nil {
		t.Fatalf("AcquireLease orphan: %v", err)
	}

	if removed, err := eng.Cleanup(); err != nil || removed != 0 {
		t.Errorf("Cleanup leased orphan: removed=%d err=%v, want 0/nil", removed, err)
	}
	if _, err := os.Stat(orphan); err != nil {
		t.Errorf("orphan missing while leased: %v", err)
	}

	eng.ReleaseLease(orphan)
	if removed, err := eng.Cleanup(); err != nil || removed != 1 {
		t.Errorf("Cleanup released orphan: removed=%d err=%v, want 1/nil", removed, err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Errorf("orphan still present after release+cleanup: stat err = %v", err)
	}
}

// TestCleanupPreservesServedArtifact pins the contract that cleanup must
// NEVER remove a non-orphan artifact file, even when no lease is held and
// the file is old.
func TestCleanupPreservesServedArtifact(t *testing.T) {
	root, file := makeTempArtifact(t)
	eng := NewEngine(nil, Config{OutputDir: root, PartialFileTTL: 5 * time.Minute}, root)

	removed, err := eng.Cleanup()
	if err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if removed != 0 {
		t.Errorf("Cleanup removed %d non-orphan entries, want 0", removed)
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("artifact file removed by Cleanup: %v", err)
	}
}

// TestCleanupHandlesMissingArtifact simulates the case where the artifact
// was already gone before Cleanup ran (TTL passed, manual delete, or the
// file never landed). Cleanup must report zero removed and zero error.
func TestCleanupHandlesMissingArtifact(t *testing.T) {
	root := t.TempDir()
	eng := NewEngine(nil, Config{OutputDir: root, PartialFileTTL: 5 * time.Minute}, root)

	// Directory exists but is empty.
	removed, err := eng.Cleanup()
	if err != nil {
		t.Fatalf("Cleanup empty dir: %v", err)
	}
	if removed != 0 {
		t.Errorf("Cleanup removed %d from empty dir, want 0", removed)
	}
}

// TestCleanupMissingRoot verifies cleanup tolerates a missing artifact root.
func TestCleanupMissingRoot(t *testing.T) {
	root := t.TempDir()
	eng := NewEngine(nil, Config{OutputDir: filepath.Join(root, "missing")}, root)
	removed, err := eng.Cleanup()
	if err != nil {
		t.Fatalf("Cleanup missing root: %v", err)
	}
	if removed != 0 {
		t.Errorf("Cleanup missing root removed %d, want 0", removed)
	}
}

// TestCleanupHandlesEmptyArtifact asserts a zero-byte artifact file is not
// treated as a "missing" file or an orphan — Cleanup must leave it alone.
func TestCleanupHandlesEmptyArtifact(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "video.mp4")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatalf("write empty: %v", err)
	}
	eng := NewEngine(nil, Config{OutputDir: root, PartialFileTTL: 5 * time.Minute}, root)

	removed, err := eng.Cleanup()
	if err != nil {
		t.Fatalf("Cleanup empty artifact: %v", err)
	}
	if removed != 0 {
		t.Errorf("Cleanup removed empty artifact: removed=%d", removed)
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("empty artifact disappeared: %v", err)
	}
}

// TestCleanupOlderThanPreservesLeased verifies the age-based TTL passes
// skip currently-leased entries.
func TestCleanupOlderThanPreservesLeased(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, ".dl_video.mp4")
	if err := os.WriteFile(file, []byte("hello artifact"), 0o600); err != nil {
		t.Fatalf("write artifact: %v", err)
	}
	eng := NewEngine(nil, Config{OutputDir: root, CompletedFileTTL: 5 * time.Minute}, root)

	// Backdate the file so it is older than the TTL window.
	past := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(file, past, past); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	if _, err := eng.AcquireLease(file); err != nil {
		t.Fatalf("AcquireLease: %v", err)
	}
	// Use "." so CleanupOlderThan resolves to the artifact root itself.
	removed, err := eng.CleanupOlderThan(".", 1*time.Minute)
	if err != nil {
		t.Fatalf("CleanupOlderThan: %v", err)
	}
	if removed != 0 {
		t.Errorf("CleanupOlderThan removed leased file: removed=%d", removed)
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("leased file removed by CleanupOlderThan: %v", err)
	}

	eng.ReleaseLease(file)
	removed, err = eng.CleanupOlderThan(".", 1*time.Minute)
	if err != nil {
		t.Fatalf("CleanupOlderThan after release: %v", err)
	}
	if removed != 1 {
		t.Errorf("CleanupOlderThan removed %d entries after release, want 1", removed)
	}
}

// TestEngineLeaseAcquisitionRejectsTraversal covers the path-confinement
// contract from the Engine accessor: even callers that hold a reference to
// the engine cannot register a lease on a path that escapes the root.
func TestEngineLeaseAcquisitionRejectsTraversal(t *testing.T) {
	root, _ := makeTempArtifact(t)
	eng := NewEngine(nil, Config{OutputDir: root, LeaseCapacity: 4}, root)

	bad := filepath.Join(root, "..", "outside.mp4")
	if _, err := eng.AcquireLease(bad); !errors.Is(err, ErrLeasePathInvalid) {
		t.Errorf("AcquireLease(traversal) err = %v, want ErrLeasePathInvalid", err)
	}
	if eng.IsLeased(bad) {
		t.Error("IsLeased reported true for traversal path")
	}
}

// TestEngineConcurrentServeCleanup exercises the race: many goroutines
// acquire/release leases on the same artifact while Cleanup runs in the
// background. Cleanup must never observe a leased entry and remove it.
func TestEngineConcurrentServeCleanup(t *testing.T) {
	root, file := makeTempArtifact(t)
	eng := NewEngine(nil, Config{OutputDir: root, PartialFileTTL: 5 * time.Minute}, root)

	// Add an orphan that cleanup would otherwise reap.
	orphan := filepath.Join(root, ".dl_concurrent")
	if err := os.MkdirAll(orphan, 0o755); err != nil {
		t.Fatalf("mkdir orphan: %v", err)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := eng.AcquireLease(file); err == nil {
					// Hold briefly to maximise the race window.
					time.Sleep(time.Millisecond)
					eng.ReleaseLease(file)
				}
			}
		}()
	}

	// Repeated cleanup passes — must never report `removed > 0` for the
	// served artifact. We only assert on the served file's survival.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 50 {
			if _, err := eng.Cleanup(); err != nil {
				t.Errorf("Cleanup during race: %v", err)
				return
			}
		}
	}()

	// Let the cleanup loop finish, then stop servers.
	<-done
	close(stop)
	wg.Wait()

	if _, err := os.Stat(file); err != nil {
		t.Errorf("served artifact removed during race: %v", err)
	}
}

// TestLeaseRegistryRejectsPathOutsideRootAbsolute is a defensive confinement
// check: an absolute path on a different temp dir is rejected even if it
// exists on disk.
func TestLeaseRegistryRejectsPathOutsideRootAbsolute(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink permission behaviour differs on Windows")
	}
	root := t.TempDir()
	reg := NewLeaseRegistry(root, 4)

	other := t.TempDir()
	outside := filepath.Join(other, "outside.mp4")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	if _, err := reg.Acquire(outside); !errors.Is(err, ErrLeasePathInvalid) {
		t.Errorf("Acquire(outside root) err = %v, want ErrLeasePathInvalid", err)
	}
}
