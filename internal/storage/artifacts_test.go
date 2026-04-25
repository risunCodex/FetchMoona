package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestArtifactStoreSaveGetDelete(t *testing.T) {
	store, err := NewArtifactStore(filepath.Join(t.TempDir(), "artifacts"), time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "source.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	artifact, err := store.SaveFile(src, "hello.txt", "text/plain", 0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(artifact.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Filename != "hello.txt" || got.ContentBytes != 5 {
		t.Fatalf("artifact = %#v", got)
	}
	if err := store.Delete(artifact.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(artifact.ID); err == nil {
		t.Fatal("expected missing artifact")
	}
}
