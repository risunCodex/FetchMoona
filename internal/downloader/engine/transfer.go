package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fetchmoona/internal/browser"
)

type probeResult struct {
	Size         int64
	AcceptRanges bool
	Filename     string
}

func probeRemote(ctx context.Context, client *browser.Client, rawURL string, headers map[string]string) (probeResult, error) {
	req := client.Get(rawURL).Header("Range", "bytes=0-0")
	for key, value := range headers {
		req = req.Header(key, value)
	}
	resp, err := req.Send(ctx)
	if err != nil {
		return probeResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return probeResult{}, fmt.Errorf("probe: unexpected status %d", resp.StatusCode)
	}
	result := probeResult{AcceptRanges: resp.StatusCode == http.StatusPartialContent || strings.EqualFold(resp.Header.Get("Accept-Ranges"), "bytes")}
	if contentRange := resp.Header.Get("Content-Range"); contentRange != "" {
		if slash := strings.LastIndexByte(contentRange, '/'); slash >= 0 {
			result.Size, _ = strconv.ParseInt(contentRange[slash+1:], 10, 64)
		}
	}
	if result.Size == 0 {
		result.Size, _ = strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64)
	}
	result.Filename = filenameFromDisposition(resp.Header.Get("Content-Disposition"))
	return result, nil
}

func filenameFromDisposition(disposition string) string {
	for _, part := range strings.Split(disposition, ";") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(strings.ToLower(part), "filename*=") {
			value := strings.Trim(strings.TrimPrefix(part, "filename*="), "\"")
			if index := strings.Index(value, "''"); index >= 0 {
				value = value[index+2:]
			}
			if decoded, err := url.QueryUnescape(value); err == nil {
				return decoded
			}
		}
		if strings.HasPrefix(strings.ToLower(part), "filename=") {
			return strings.Trim(strings.TrimPrefix(part, "filename="), "\"")
		}
	}
	return ""
}

func extFromURL(rawURL string) string {
	clean := rawURL
	if index := strings.IndexAny(clean, "?#"); index >= 0 {
		clean = clean[:index]
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(clean)), ".")
	return ext
}

// ChunkInfo describes a byte range to download.
type ChunkInfo struct {
	Index int
	Start int64
	End   int64 // inclusive
}

const copyBufSize = 64 * 1024 // 64 KB copy buffer

// assembleJob describes a chunk to assemble: its index, byte offset, file path, and expected size.
type assembleJob struct {
	index     int
	offset    int64
	chunkPath string
	size      int64 // expected size for verification
}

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
func downloadChunk(ctx context.Context, client *browser.Client, url string, chunk ChunkInfo, dir string, staleTimeout time.Duration, headers map[string]string, onBytes progressFn) (int64, error) {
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
func downloadFull(ctx context.Context, client *browser.Client, url, output string, staleTimeout time.Duration, maxSize int64, headers map[string]string, onBytes progressFn) (int64, error) {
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
// Uses parallel writes with pre-allocated file for 10-16× speedup on large files.
func assembleChunks(dir string, totalChunks int, finalPath string, chunks ...ChunkInfo) (int64, error) {
	// Calculate total size from chunks if available
	var totalSize int64
	if len(chunks) > 0 {
		for _, chunk := range chunks {
			totalSize += chunk.End - chunk.Start + 1
		}
	}

	// Create and pre-allocate output file
	out, err := os.Create(finalPath)
	if err != nil {
		return 0, err
	}
	defer out.Close()

	// Pre-allocate file if we know the size
	if totalSize > 0 {
		if err := out.Truncate(totalSize); err != nil {
			return 0, fmt.Errorf("pre-allocate output file: %w", err)
		}
	}

	// Determine parallelism level (max 8 workers to avoid file descriptor exhaustion)
	maxWorkers := 8
	if totalChunks < maxWorkers {
		maxWorkers = totalChunks
	}

	// Build job queue
	jobs := make([]assembleJob, totalChunks)
	for i := 0; i < totalChunks; i++ {
		jobs[i] = assembleJob{
			index:     i,
			chunkPath: filepath.Join(dir, fmt.Sprintf("chunk_%04d", i)),
		}
		if len(chunks) > 0 && i < len(chunks) {
			jobs[i].offset = chunks[i].Start
			jobs[i].size = chunks[i].End - chunks[i].Start + 1
		}
	}

	// Error channel to collect errors from workers
	errCh := make(chan error, totalChunks)

	// Worker pool
	var wg sync.WaitGroup
	sem := make(chan struct{}, maxWorkers)

	for _, j := range jobs {
		wg.Add(1)
		sem <- struct{}{} // acquire semaphore

		go func(job assembleJob) {
			defer wg.Done()
			defer func() { <-sem }() // release semaphore

			// Open chunk file
			in, err := os.Open(job.chunkPath)
			if err != nil {
				errCh <- fmt.Errorf("open chunk %d: %w", job.index, err)
				return
			}
			defer in.Close()

			// Verify chunk size if expected
			if job.size > 0 {
				info, err := in.Stat()
				if err != nil {
					errCh <- fmt.Errorf("stat chunk %d: %w", job.index, err)
					return
				}
				if info.Size() != job.size {
					errCh <- fmt.Errorf("download: chunk %d size mismatch: got %d, want %d", job.index, info.Size(), job.size)
					return
				}
			}

			// Seek to offset in output file and copy
			// Each worker needs its own file descriptor to avoid seek race conditions
			outFd, err := os.OpenFile(finalPath, os.O_RDWR, 0644)
			if err != nil {
				errCh <- fmt.Errorf("open output for chunk %d: %w", job.index, err)
				return
			}
			defer outFd.Close()

			if _, err := outFd.Seek(job.offset, io.SeekStart); err != nil {
				errCh <- fmt.Errorf("seek to offset %d for chunk %d: %w", job.offset, job.index, err)
				return
			}

			// Use buffered copy for better performance
			buf := make([]byte, copyBufSize)
			if _, err := io.CopyBuffer(outFd, in, buf); err != nil {
				errCh <- fmt.Errorf("copy chunk %d: %w", job.index, err)
				return
			}
		}(j)
	}

	wg.Wait()
	close(errCh)

	// Check for errors
	for err := range errCh {
		if err != nil {
			return 0, err
		}
	}

	// Sync output file to ensure all data is flushed to disk
	if err := out.Sync(); err != nil {
		return 0, fmt.Errorf("sync output file: %w", err)
	}

	return totalSize, nil
}

// RetryStrategy configures exponential backoff for retryable operations.
type RetryStrategy struct {
	MaxRetries    int
	InitialDelay  time.Duration
	MaxDelay      time.Duration
	BackoffFactor float64
}

// addJitter adds random jitter up to 25% of the base delay to prevent
// thundering herd when multiple clients retry simultaneously.
func addJitter(delay time.Duration) time.Duration {
	maxJitter := int64(delay / 4)
	if maxJitter <= 0 {
		return delay
	}
	jitter := time.Duration(rand.Int63n(maxJitter))
	return delay + jitter
}

// DefaultStrategy returns the default retry policy: 5 retries, 500ms initial,
// 30s max, doubling each attempt.
func DefaultStrategy() RetryStrategy {
	return RetryStrategy{
		MaxRetries:    5,
		InitialDelay:  500 * time.Millisecond,
		MaxDelay:      30 * time.Second,
		BackoffFactor: 2.0,
	}
}

// delayFor returns the backoff delay for a given attempt (0-indexed).
func (s RetryStrategy) delayFor(attempt int) time.Duration {
	d := float64(s.InitialDelay)
	for i := 0; i < attempt; i++ {
		d *= s.BackoffFactor
		if time.Duration(d) >= s.MaxDelay {
			return s.MaxDelay
		}
	}
	delay := time.Duration(d)
	if delay > s.MaxDelay {
		return s.MaxDelay
	}
	return addJitter(delay)
}

// WithRetries runs fn with exponential backoff until it succeeds, the context
// is cancelled, the error is deemed non-retryable, or retries are exhausted.
func WithRetries[T any](ctx context.Context, strategy RetryStrategy, fn func() (T, error), isRetryable func(error) bool) (T, error) {
	var zero T
	var lastErr error

	for attempt := 0; attempt <= strategy.MaxRetries; attempt++ {
		if attempt > 0 {
			delay := strategy.delayFor(attempt - 1)
			select {
			case <-ctx.Done():
				return zero, ctx.Err()
			case <-time.After(delay):
			}
		}

		result, err := fn()
		if err == nil {
			return result, nil
		}
		lastErr = err

		if isRetryable != nil && !isRetryable(err) {
			return zero, err
		}
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
	}

	return zero, lastErr
}

// PartState persists per-chunk completion so an interrupted download can resume.
type PartState struct {
	URL       string `json:"url"`
	TotalSize int64  `json:"total_size"`
	ChunkSize int64  `json:"chunk_size"`
	Completed []bool `json:"completed"` // index-aligned with chunk plan
}

// SaveState atomically writes the part state to path.
func SaveState(path string, state *PartState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadState reads a previously saved part state from path.
func LoadState(path string) (*PartState, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var state PartState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

// matches reports whether a saved state is compatible with a fresh plan.
func (s *PartState) matches(url string, totalSize, chunkSize int64) bool {
	return s.URL == url && s.TotalSize == totalSize && s.ChunkSize == chunkSize
}

// remaining returns the indices of chunks still needing download.
func (s *PartState) remaining() []int {
	var out []int
	for i, done := range s.Completed {
		if !done {
			out = append(out, i)
		}
	}
	return out
}

// completedCount returns how many chunks are already done.
func (s *PartState) completedCount() int {
	n := 0
	for _, done := range s.Completed {
		if done {
			n++
		}
	}
	return n
}
