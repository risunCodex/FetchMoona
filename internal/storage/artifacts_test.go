package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStoreSaveAndGet(t *testing.T) {
	store, err := NewArtifactStore(t.TempDir(), time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "demo.mp4")
	if err := os.WriteFile(src, []byte("demo"), 0o644); err != nil {
		t.Fatal(err)
	}
	artifact, err := store.SaveFile(src, "demo.mp4", "video/mp4", 4)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := store.Get(artifact.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Filename != "demo.mp4" {
		t.Fatalf("filename = %q", stored.Filename)
	}
	if _, err := os.Stat(stored.Path); err != nil {
		t.Fatalf("artifact path missing: %v", err)
	}
}

func TestStoreCleanupExpired(t *testing.T) {
	store, err := NewArtifactStore(t.TempDir(), 5*time.Millisecond, 0)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "expired.mp4")
	if err := os.WriteFile(src, []byte("demo"), 0o644); err != nil {
		t.Fatal(err)
	}
	artifact, err := store.SaveFile(src, "expired.mp4", "video/mp4", 4)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if err := store.CleanupExpired(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(artifact.ID); err == nil {
		t.Fatal("expected missing expired artifact")
	}
}

func TestStoreQuotaRemovesOldest(t *testing.T) {
	store, err := NewArtifactStore(t.TempDir(), time.Minute, 5)
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string) string {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte("1234"), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	first, err := store.SaveFile(write("one.bin"), "one.bin", "application/octet-stream", 4)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveFile(write("two.bin"), "two.bin", "application/octet-stream", 4); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(first.ID); err == nil {
		t.Fatal("expected oldest artifact to be evicted")
	}
}

func TestStoreRejectsArtifactEvictedByOwnQuota(t *testing.T) {
	store, err := NewArtifactStore(t.TempDir(), time.Minute, 3)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "oversized.bin")
	if err := os.WriteFile(src, []byte("1234"), 0o644); err != nil {
		t.Fatal(err)
	}
	artifact, err := store.SaveFile(src, "oversized.bin", "application/octet-stream", 4)
	if err == nil {
		t.Fatalf("expected quota error, got artifact %#v", artifact)
	}
}

func TestMoveFileFallsBackCleanly(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src.bin")
	dstDir := t.TempDir()
	dst := filepath.Join(dstDir, "dst.bin")
	if err := os.WriteFile(src, []byte("demo"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := moveFile(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("dst missing: %v", err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("src still exists: %v", err)
	}
}
