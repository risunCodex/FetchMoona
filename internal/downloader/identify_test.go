package downloader

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIdentifyMediaExtension(t *testing.T) {
	identity := IdentifyMediaExtension(".webp")
	if identity.Category != Image || identity.MIME != "image/webp" {
		t.Fatalf("IdentifyMediaExtension(webp) = %#v, want image/webp", identity)
	}
	if identity := IdentifyMediaExtension("unknown"); identity.Category != Unknown {
		t.Fatalf("IdentifyMediaExtension(unknown) = %#v, want unknown", identity)
	}
}

func TestIdentifyMediaFilePrefersMagicBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "misleading.mp4")
	if err := os.WriteFile(path, append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 512)...), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	identity, err := IdentifyMediaFile(path, "mp4")
	if err != nil {
		t.Fatalf("IdentifyMediaFile() error = %v", err)
	}
	if identity.Category != Image || identity.MIME != "image/png" {
		t.Fatalf("IdentifyMediaFile() = %#v, want image/png from file bytes", identity)
	}
}

func TestIdentifyMediaFileFallsBackToDeclaredExtension(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opaque")
	if err := os.WriteFile(path, []byte("opaque media artifact"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	identity, err := IdentifyMediaFile(path, "mp3")
	if err != nil {
		t.Fatalf("IdentifyMediaFile() error = %v", err)
	}
	if identity.Category != Audio || identity.MIME != "audio/mpeg" {
		t.Fatalf("IdentifyMediaFile() = %#v, want audio/mpeg extension fallback", identity)
	}
}
