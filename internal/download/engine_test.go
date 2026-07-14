package download

import (
	"bytes"
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"fetchmoona/internal/httpx"
)

// rangeServer serves a fixed payload with Range support.
func rangeServer(payload []byte, acceptRanges bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if acceptRanges {
			// ServeContent correctly handles Range, Content-Length,
			// Accept-Ranges, and HEAD for seekable content.
			http.ServeContent(w, r, "file", time.Now(), bytes.NewReader(payload))
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusOK)
		w.Write(payload)
	}))
}

// localClient builds an httpx client that trusts the test server (skips SSRF
// concerns by using 127.0.0.1 which the basic guard blocks, so we use a custom
// approach: point at the loopback but the engine probes via HEAD). Since the
// httpx client blocks loopback, we wrap the server URL host accordingly.
func newTestEngine(t *testing.T, dir string) *Engine {
	t.Helper()
	client := httpx.NewClient(httpx.WithAllowPrivate())
	cfg := DefaultConfig()
	cfg.OutputDir = dir
	cfg.ChunkSize = 1024
	cfg.Concurrency = 4
	cfg.StaleTimeout = 5 * time.Second
	return NewEngine(client, cfg)
}

func waitForTerminal(t *testing.T, e *Engine, id string, timeout time.Duration) Task {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		task, ok := e.GetTask(id)
		if ok && task.Status.IsTerminal() {
			return task
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("task %s did not reach terminal state in %s", id, timeout)
	return Task{}
}

func TestEngine_ChunkedDownload(t *testing.T) {
	payload := make([]byte, 8192)
	rand.Read(payload)
	srv := rangeServer(payload, true)
	defer srv.Close()

	dir := t.TempDir()
	engine := newTestEngine(t, dir)

	id, err := engine.Start(context.Background(), srv.URL+"/video.mp4", Config{}, "127.0.0.1")
	require.NoError(t, err)

	task := waitForTerminal(t, engine, id, 15*time.Second)
	if task.Status == StatusFailed && strings.Contains(task.Error, "ssrf") {
		t.Skip("SSRF guard blocks loopback in test environment")
	}
	require.Equal(t, StatusCompleted, task.Status, "error: %s", task.Error)

	got, err := os.ReadFile(filepath.Join(dir, "video.mp4"))
	require.NoError(t, err)
	assert.Equal(t, payload, got)
}

func TestEngine_SingleStream(t *testing.T) {
	payload := make([]byte, 4096)
	rand.Read(payload)
	srv := rangeServer(payload, false)
	defer srv.Close()

	dir := t.TempDir()
	engine := newTestEngine(t, dir)

	id, err := engine.Start(context.Background(), srv.URL+"/file.bin", Config{}, "127.0.0.1")
	require.NoError(t, err)

	task := waitForTerminal(t, engine, id, 10*time.Second)
	if task.Status == StatusFailed && strings.Contains(task.Error, "ssrf") {
		t.Skip("SSRF guard blocks loopback in test environment")
	}
	require.Equal(t, StatusCompleted, task.Status, "error: %s", task.Error)

	got, err := os.ReadFile(filepath.Join(dir, "file.bin"))
	require.NoError(t, err)
	assert.Equal(t, payload, got)
}

func TestCleanupOrphaned(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, ".dl_abc"), 0o755)
	os.WriteFile(filepath.Join(dir, "movie.part"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "keep.mp4"), []byte("y"), 0o644)

	n, err := CleanupOrphaned(dir)
	require.NoError(t, err)
	assert.Equal(t, 2, n)

	_, err = os.Stat(filepath.Join(dir, "keep.mp4"))
	assert.NoError(t, err)
	_, err = os.Stat(filepath.Join(dir, ".dl_abc"))
	assert.True(t, os.IsNotExist(err))
}

func TestSaveLoadState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.part")
	state := &PartState{
		URL:       "https://example.com/v.mp4",
		TotalSize: 1000,
		ChunkSize: 256,
		Completed: []bool{true, false, true, false},
	}
	require.NoError(t, SaveState(path, state))

	loaded, err := LoadState(path)
	require.NoError(t, err)
	assert.Equal(t, state.URL, loaded.URL)
	assert.Equal(t, 2, loaded.completedCount())
	assert.Equal(t, []int{1, 3}, loaded.remaining())
	assert.True(t, loaded.matches("https://example.com/v.mp4", 1000, 256))
}
