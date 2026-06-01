package download

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"

	"fetchmoona/internal/httpx"
)

// ChunkInfo describes a byte range to download.
type ChunkInfo struct {
	Index int
	Start int64
	End   int64 // inclusive
}

const copyBufSize = 64 * 1024 // 64 KB copy buffer

// progressFn is called with the number of bytes transferred since the last call.
type progressFn func(n int64)

// copyWithStale copies from src to dst, aborting via cancel if no bytes flow for
// staleTimeout. It reports incremental progress through onBytes.
func copyWithStale(ctx context.Context, cancel context.CancelFunc, dst io.Writer, src io.Reader, staleTimeout time.Duration, onBytes progressFn) (int64, error) {
	var lastActivity atomic.Int64
	lastActivity.Store(time.Now().UnixNano())

	// Guard against zero/negative timeout (would panic in NewTicker).
	if staleTimeout <= 0 {
		staleTimeout = 60 * time.Second
	}

	// Watchdog: cancel the context if reads stall.
	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(staleTimeout / 2)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				last := time.Unix(0, lastActivity.Load())
				if time.Since(last) >= staleTimeout {
					cancel()
					return
				}
			}
		}
	}()

	buf := make([]byte, copyBufSize)
	var total int64
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			lastActivity.Store(time.Now().UnixNano())
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return total, werr
			}
			total += int64(n)
			if onBytes != nil {
				onBytes(int64(n))
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				return total, nil
			}
			if ctx.Err() != nil {
				return total, fmt.Errorf("%w: %v", errStale, ctx.Err())
			}
			return total, rerr
		}
	}
}

// errStale indicates a download was aborted due to no data received within the stale timeout.
var errStale = fmt.Errorf("download: connection stale, no data received within timeout")

// downloadChunk downloads a single byte range to dir/chunk_NNNN.
func downloadChunk(ctx context.Context, client *httpx.Client, url string, chunk ChunkInfo, dir string, staleTimeout time.Duration, headers map[string]string, onBytes progressFn) (int64, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	rangeHeader := fmt.Sprintf("bytes=%d-%d", chunk.Start, chunk.End)
	req := client.Get(url).Header("Range", rangeHeader)
	for k, v := range headers {
		req = req.Header(k, v)
	}
	resp, err := req.Send(ctx)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent && resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("unexpected status %d for chunk %d", resp.StatusCode, chunk.Index)
	}

	path := filepath.Join(dir, fmt.Sprintf("chunk_%04d", chunk.Index))
	f, err := os.Create(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	n, err := copyWithStale(ctx, cancel, f, resp.Body, staleTimeout, onBytes)
	if err != nil {
		return n, err
	}

	// Sync to ensure data is flushed to disk before assembly.
	if syncErr := f.Sync(); syncErr != nil {
		return n, fmt.Errorf("sync chunk %d: %w", chunk.Index, syncErr)
	}

	return n, nil
}

// downloadFull downloads an entire resource as a single stream to output.
func downloadFull(ctx context.Context, client *httpx.Client, url, output string, staleTimeout time.Duration, maxSize int64, headers map[string]string, onBytes progressFn) (int64, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	req := client.Get(url)
	for k, v := range headers {
		req = req.Header(k, v)
	}
	resp, err := req.Send(ctx)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return 0, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	if maxSize > 0 {
		if raw := resp.Header.Get("Content-Length"); raw != "" {
			if contentLength, err := strconv.ParseInt(raw, 10, 64); err == nil && contentLength > maxSize {
				return 0, fmt.Errorf("download: file too large: %d bytes (max %d)", contentLength, maxSize)
			}
		}
	}

	f, err := os.Create(output)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	reader := resp.Body
	if maxSize > 0 {
		limited := &io.LimitedReader{R: resp.Body, N: maxSize + 1}
		n, err := copyWithStale(ctx, cancel, f, limited, staleTimeout, onBytes)
		if n > maxSize || limited.N == 0 {
			return n, fmt.Errorf("download: file exceeded max size %d", maxSize)
		}
		return n, err
	}

	return copyWithStale(ctx, cancel, f, reader, staleTimeout, onBytes)
}

// assembleChunks concatenates chunk_0000..chunk_NNNN into finalPath.
// If chunks is provided, verifies each chunk's size matches the expected range.
func assembleChunks(dir string, totalChunks int, finalPath string, chunks ...ChunkInfo) (int64, error) {
	out, err := os.Create(finalPath)
	if err != nil {
		return 0, err
	}
	defer out.Close()

	var total int64
	for i := 0; i < totalChunks; i++ {
		chunkPath := filepath.Join(dir, fmt.Sprintf("chunk_%04d", i))

		// Verify chunk size if chunk info is available.
		if len(chunks) > 0 && i < len(chunks) {
			info, err := os.Stat(chunkPath)
			if err != nil {
				return total, fmt.Errorf("stat chunk %d: %w", i, err)
			}
			expected := chunks[i].End - chunks[i].Start + 1
			if info.Size() != expected {
				return total, fmt.Errorf("download: chunk %d size mismatch: got %d, want %d", i, info.Size(), expected)
			}
		}

		in, err := os.Open(chunkPath)
		if err != nil {
			return total, fmt.Errorf("open chunk %d: %w", i, err)
		}
		n, err := io.Copy(out, in)
		in.Close()
		if err != nil {
			return total, fmt.Errorf("copy chunk %d: %w", i, err)
		}
		total += n
	}
	return total, nil
}
