package workspace

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRootAndDir(t *testing.T) {
	dir := t.TempDir()
	SetRoot(dir)
	defer SetRoot(filepath.Join(os.TempDir(), "fetchmoona"))

	assert.Equal(t, dir, Root())
	assert.Equal(t, filepath.Join(dir, "downloads"), Dir("downloads"))
}

func TestEnsure(t *testing.T) {
	dir := t.TempDir()
	SetRoot(dir)
	defer SetRoot(filepath.Join(os.TempDir(), "fetchmoona"))

	path, err := Ensure("subdir")
	require.NoError(t, err)
	assert.DirExists(t, path)
	assert.Equal(t, filepath.Join(dir, "subdir"), path)
}

func TestTempFileAndDir(t *testing.T) {
	dir := t.TempDir()
	SetRoot(dir)
	defer SetRoot(filepath.Join(os.TempDir(), "fetchmoona"))

	f, err := TempFile("test_*.tmp")
	require.NoError(t, err)
	f.Close()
	assert.FileExists(t, f.Name())

	td, err := TempDir("work_")
	require.NoError(t, err)
	assert.DirExists(t, td)
}

func TestCleanup(t *testing.T) {
	dir := t.TempDir()
	SetRoot(dir)
	defer SetRoot(filepath.Join(os.TempDir(), "fetchmoona"))

	// Create orphaned artifacts
	os.MkdirAll(filepath.Join(dir, ".dl_abc123"), 0o755)
	os.WriteFile(filepath.Join(dir, "video.part"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "state.part.tmp"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(dir, "merge_xyz"), 0o755)
	os.WriteFile(filepath.Join(dir, "keep.mp4"), []byte("y"), 0o644)

	n, err := Cleanup()
	require.NoError(t, err)
	assert.Equal(t, 4, n)

	// keep.mp4 should survive
	assert.FileExists(t, filepath.Join(dir, "keep.mp4"))
	assert.NoDirExists(t, filepath.Join(dir, ".dl_abc123"))
}

func TestCleanupOlderThan(t *testing.T) {
	dir := t.TempDir()
	SetRoot(dir)
	defer SetRoot(filepath.Join(os.TempDir(), "fetchmoona"))

	subdir := filepath.Join(dir, "output")
	os.MkdirAll(subdir, 0o755)

	// Create old file
	oldFile := filepath.Join(subdir, "old.mp4")
	os.WriteFile(oldFile, []byte("old"), 0o644)
	os.Chtimes(oldFile, time.Now().Add(-2*time.Hour), time.Now().Add(-2*time.Hour))

	// Create new file
	os.WriteFile(filepath.Join(subdir, "new.mp4"), []byte("new"), 0o644)

	n, err := CleanupOlderThan("output", 1*time.Hour)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.NoFileExists(t, oldFile)
	assert.FileExists(t, filepath.Join(subdir, "new.mp4"))
}

func TestMinimalEnv(t *testing.T) {
	env := MinimalEnv()
	// Should have at least PATH
	found := false
	for _, e := range env {
		if len(e) > 5 && e[:5] == "PATH=" {
			found = true
		}
	}
	assert.True(t, found, "PATH should be in MinimalEnv")
}
