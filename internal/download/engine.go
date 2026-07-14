package download

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"fetchmoona/internal/ffmpeg"
	"fetchmoona/internal/httpx"
	"fetchmoona/internal/media"
	"fetchmoona/internal/security"
)

// Engine orchestrates downloads: probing, chunk planning, execution, assembly.
type Engine struct {
	client      *httpx.Client
	tracker     *ProgressTracker
	config      Config
	log         *slog.Logger
	slots       chan struct{} // server-wide download concurrency limiter
	diskChecker DiskSpaceChecker

	mu      sync.Mutex
	cancels map[string]context.CancelFunc

	// Per-IP download limiter
	ipTrackerMu sync.RWMutex
	ipTracker   map[string]*atomic.Int32 // IP -> active download count
	maxPerIP    int                      // max concurrent downloads per IP

	// Disk quota settings
	minDiskSpaceGB int
}

// NewEngine creates a download engine with the given client and base config.
func NewEngine(client *httpx.Client, cfg Config) *Engine {
	maxDL := cfg.MaxConcurrentDownloads
	if maxDL <= 0 {
		maxDL = 6
	}
	maxPerIP := cfg.MaxConcurrentPerIP
	if maxPerIP <= 0 {
		maxPerIP = 3
	}
	return &Engine{
		client:         client,
		tracker:        NewTracker(),
		config:         cfg.withDefaults(),
		log:            slog.Default(),
		slots:          make(chan struct{}, maxDL),
		cancels:        make(map[string]context.CancelFunc),
		ipTracker:      make(map[string]*atomic.Int32),
		maxPerIP:       maxPerIP,
		minDiskSpaceGB: cfg.MinDiskSpaceGB,
		diskChecker:    &DefaultDiskSpaceChecker{},
	}
}

// Tracker exposes the progress tracker for eviction.
func (e *Engine) Tracker() *ProgressTracker { return e.tracker }

// GetTask returns the current state of a task.
func (e *Engine) GetTask(id string) (Task, bool) { return e.tracker.GetTask(id) }

// ResolvePath resolves a base filename to its full path within the engine's output directory.
func (e *Engine) ResolvePath(baseName string) string {
	return filepath.Join(e.config.OutputDir, filepath.Base(baseName))
}

// Stats returns aggregate download statistics.
func (e *Engine) Stats() DownloadStats { return e.tracker.Stats() }

// Cancel aborts a running download and cleans up its temp files.
func (e *Engine) Cancel(id string) error {
	e.mu.Lock()
	cancel, ok := e.cancels[id]
	e.mu.Unlock()
	if !ok {
		return fmt.Errorf("task not found or already finished: %s", id)
	}
	cancel()
	return e.tracker.Cancel(id)
}

// CancelAll aborts all running downloads. Used during graceful shutdown.
func (e *Engine) CancelAll() {
	e.mu.Lock()
	for id, cancel := range e.cancels {
		cancel()
		delete(e.cancels, id)
	}
	e.mu.Unlock()
}

// acquireIPSlot checks and increments the per-IP download counter.
// Returns error if the IP has reached its concurrent limit.
func (e *Engine) acquireIPSlot(ip string) error {
	e.ipTrackerMu.Lock()
	defer e.ipTrackerMu.Unlock()

	counter, exists := e.ipTracker[ip]
	if !exists {
		counter = &atomic.Int32{}
		e.ipTracker[ip] = counter
	}

	current := counter.Load()
	if int(current) >= e.maxPerIP {
		return fmt.Errorf("too many concurrent downloads from your IP (max %d)", e.maxPerIP)
	}

	counter.Add(1)
	return nil
}

// releaseIPSlot decrements the per-IP download counter.
func (e *Engine) releaseIPSlot(ip string) {
	e.ipTrackerMu.RLock()
	counter, exists := e.ipTracker[ip]
	e.ipTrackerMu.RUnlock()

	if !exists {
		return
	}

	newVal := counter.Add(-1)
	// Cleanup if counter reaches 0 to prevent memory leak
	if newVal <= 0 {
		e.ipTrackerMu.Lock()
		// Double-check under write lock
		if counter.Load() <= 0 {
			delete(e.ipTracker, ip)
		}
		e.ipTrackerMu.Unlock()
	}
}

// GetActiveIPCount returns the number of active downloads for a specific IP.
func (e *Engine) GetActiveIPCount(ip string) int {
	e.ipTrackerMu.RLock()
	defer e.ipTrackerMu.RUnlock()

	if counter, exists := e.ipTracker[ip]; exists {
		return int(counter.Load())
	}
	return 0
}

// checkDiskSpace verifies there's enough free disk space before starting a download.
// Returns error if available space is below the configured minimum.
func (e *Engine) checkDiskSpace() error {
	if e.minDiskSpaceGB <= 0 {
		return nil // Disk quota check disabled
	}

	available, err := e.diskChecker.GetAvailableSpace(e.config.OutputDir)
	if err != nil {
		return fmt.Errorf("failed to check disk space: %w", err)
	}

	minBytes := int64(e.minDiskSpaceGB) * 1024 * 1024 * 1024
	if available < minBytes {
		return fmt.Errorf("insufficient disk space: %.2fGB available, need %dGB",
			float64(available)/(1024*1024*1024), e.minDiskSpaceGB)
	}

	return nil
}

// Start begins an async download and returns its task ID immediately.
// clientIP is used for per-IP concurrent limiting.
func (e *Engine) Start(ctx context.Context, url string, override Config, clientIP string) (string, error) {
	cfg := e.mergeConfig(override)

	// Check per-IP limit BEFORE registering task or acquiring slots
	if clientIP != "" {
		if err := e.acquireIPSlot(clientIP); err != nil {
			return "", err
		}
	}

	// Check disk space before starting download
	if err := e.checkDiskSpace(); err != nil {
		if clientIP != "" {
			e.releaseIPSlot(clientIP)
		}
		return "", fmt.Errorf("disk space check failed: %w", err)
	}

	id := uuid.New().String()
	task := Task{
		ID:        id,
		URL:       url,
		Status:    StatusQueued,
		CreatedAt: time.Now(),
	}
	e.tracker.Register(task)

	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	e.mu.Lock()
	e.cancels[id] = cancel
	e.mu.Unlock()

	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				e.log.Error("download goroutine panic recovered",
					slog.String("task", id), slog.Any("panic", rec))
				e.tracker.Fail(id, "internal error during download")
			}
			e.mu.Lock()
			delete(e.cancels, id)
			e.mu.Unlock()
			cancel()
			if clientIP != "" {
				e.releaseIPSlot(clientIP)
			}
		}()

		// Acquire server-wide download slot (timeout from config).
		queueTimeout := e.config.QueueTimeout
		if queueTimeout == 0 {
			queueTimeout = 10 * time.Second
		}
		
		select {
		case e.slots <- struct{}{}:
		case <-runCtx.Done():
			e.tracker.Fail(id, "cancelled while queued")
			return
		case <-time.After(queueTimeout):
			e.tracker.Fail(id, "download queue full, try again later")
			return
		}
		defer func() { <-e.slots }()

		start := time.Now()
		if err := e.run(runCtx, id, url, cfg); err != nil {
			if runCtx.Err() != nil {
				e.log.Info("download cancelled", slog.String("task", id))
				return
			}
			e.log.Warn("download failed", slog.String("task", id), slog.String("error", err.Error()))
			e.tracker.Fail(id, "download failed")
		} else {
			task, _ := e.tracker.GetTask(id)
			sizeMB := float64(task.TotalSize) / (1024 * 1024)
			elapsed := time.Since(start)
			speed := sizeMB / elapsed.Seconds()
			e.log.Info("download completed",
				slog.String("task", id),
				slog.String("size", fmt.Sprintf("%.1fMB", sizeMB)),
				slog.Duration("duration", elapsed),
				slog.String("speed", fmt.Sprintf("%.1fMB/s", speed)),
			)
		}
	}()

	return id, nil
}

// mergeConfig overlays a per-request config on top of the engine defaults.
func (e *Engine) mergeConfig(o Config) Config {
	cfg := e.config
	if o.ChunkSize > 0 {
		cfg.ChunkSize = o.ChunkSize
	}
	if o.Concurrency > 0 {
		cfg.Concurrency = o.Concurrency
	}
	if o.StaleTimeout > 0 {
		cfg.StaleTimeout = o.StaleTimeout
	}
	if o.MaxFileSize > 0 {
		cfg.MaxFileSize = o.MaxFileSize
	}
	if o.OutputDir != "" {
		cfg.OutputDir = o.OutputDir
	}
	if o.Filename != "" {
		cfg.Filename = o.Filename
	}
	if o.MaxConcurrency > 0 {
		cfg.MaxConcurrency = o.MaxConcurrency
	}
	if len(o.Headers) > 0 {
		cfg.Headers = o.Headers
	}
	if o.AudioURL != "" {
		cfg.AudioURL = o.AudioURL
	}
	if o.AudioOnly {
		cfg.AudioOnly = true
	}
	if o.Format != "" {
		cfg.Format = o.Format
	}
	return cfg
}

// run executes the full download lifecycle for a task.
func (e *Engine) run(ctx context.Context, id, url string, cfg Config) error {
	// Auto-merge path: download video + audio in parallel, then ffmpeg merge.
	if cfg.AudioURL != "" {
		return e.runMerge(ctx, id, url, cfg)
	}

	// Audio-only path: download source, then convert to target audio format.
	if cfg.AudioOnly {
		return e.runAudioConvert(ctx, id, url, cfg)
	}

	probeResult, err := e.probe(ctx, url, cfg)
	if err != nil {
		return fmt.Errorf("probe failed: %w", err)
	}
	size := probeResult.Size
	acceptRanges := probeResult.AcceptRanges

	if cfg.MaxFileSize > 0 && size > cfg.MaxFileSize {
		return fmt.Errorf("file too large: %d bytes (max %d)", size, cfg.MaxFileSize)
	}

	// Use probe filename as fallback if no explicit filename set.
	if cfg.Filename == "" && probeResult.Filename != "" {
		cfg.Filename = probeResult.Filename
	}

	output, err := e.resolveOutput(url, cfg)
	if err != nil {
		return err
	}

	// Skip if the file already exists with a matching size.
	if size > 0 {
		if fi, statErr := os.Stat(output); statErr == nil && fi.Size() == size {
			e.tracker.SetTotal(id, size, 0)
			e.tracker.Complete(id, output)
			return nil
		}
	}

	if err := os.MkdirAll(cfg.OutputDir, 0o755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}

	useChunks := acceptRanges && size > cfg.ChunkSize && cfg.Concurrency > 1

	sizeMB := fmt.Sprintf("%.1fMB", float64(size)/(1024*1024))
	if useChunks {
		chunks := len(planChunks(size, cfg.ChunkSize))
		e.log.Info("download started", slog.String("task", id), slog.String("size", sizeMB), slog.Int("chunks", chunks))
	} else {
		e.log.Info("download started", slog.String("task", id), slog.String("size", sizeMB), slog.String("mode", "single"))
	}

	if useChunks {
		return e.runChunked(ctx, id, url, output, size, cfg)
	}
	return e.runSingle(ctx, id, url, output, size, cfg)
}

// runMerge downloads video + audio in parallel, then merges with ffmpeg.
func (e *Engine) runMerge(ctx context.Context, id, videoURL string, cfg Config) error {
	if !ffmpeg.Available() {
		return fmt.Errorf("merge: ffmpeg not found, required for video+audio merge")
	}

	output, err := e.resolveOutput(videoURL, cfg)
	if err != nil {
		return err
	}
	// Ensure output is .mp4
	if ext := media.ExtFromURL(output); ext != "mp4" {
		output = strings.TrimSuffix(output, "."+ext) + ".mp4"
	}

	if err := os.MkdirAll(cfg.OutputDir, 0o755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}

	// Temp dir for video + audio parts.
	workDir := filepath.Join(cfg.OutputDir, ".merge_"+id)
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return fmt.Errorf("create merge workspace: %w", err)
	}
	defer os.RemoveAll(workDir)

	videoPath := filepath.Join(workDir, "video.mp4")
	audioPath := filepath.Join(workDir, "audio.m4a")

	e.tracker.SetStatus(id, StatusDownloading)
	e.log.Info("download started", slog.String("task", id), slog.String("mode", "merge"))

	// Download video + audio in parallel using full pipeline (chunked if possible).
	var wg sync.WaitGroup
	var videoErr, audioErr error

	wg.Add(2)
	go func() {
		defer wg.Done()
		defer func() {
			if rec := recover(); rec != nil {
				videoErr = fmt.Errorf("merge: video download panic: %v", rec)
			}
		}()
		videoErr = e.downloadToFile(ctx, videoURL, videoPath, cfg)
	}()
	go func() {
		defer wg.Done()
		defer func() {
			if rec := recover(); rec != nil {
				audioErr = fmt.Errorf("merge: audio download panic: %v", rec)
			}
		}()
		audioErr = e.downloadToFile(ctx, cfg.AudioURL, audioPath, cfg)
	}()
	wg.Wait()

	if videoErr != nil {
		return fmt.Errorf("video download: %w", videoErr)
	}
	if audioErr != nil {
		return fmt.Errorf("audio download: %w", audioErr)
	}

	// Merge phase.
	e.tracker.SetStatus(id, StatusAssembling)

	if err := ffmpeg.Merge(ctx, ffmpeg.MergeConfig{
		VideoPath:  videoPath,
		AudioPath:  audioPath,
		OutputPath: output,
		Format:     "mp4",
	}); err != nil {
		return fmt.Errorf("ffmpeg merge: %w", err)
	}

	// Report final size from merged output.
	if fi, err := os.Stat(output); err == nil {
		e.tracker.SetTotal(id, fi.Size(), 0)
		e.tracker.Update(id, fi.Size(), 0)
	}
	e.tracker.Complete(id, output)
	return nil
}

// downloadToFile downloads a URL to a local file using probe + chunked/single logic.
func (e *Engine) downloadToFile(ctx context.Context, url, output string, cfg Config) error {
	probeResult, err := e.probe(ctx, url, cfg)
	if err != nil {
		// Probe failed — try single stream as fallback.
		var downloaded atomic.Int64
		onBytes := func(n int64) { downloaded.Add(n) }
		_, err = downloadFull(ctx, e.client, url, output, cfg.StaleTimeout, cfg.MaxFileSize, cfg.Headers, onBytes)
		return err
	}

	size := probeResult.Size
	acceptRanges := probeResult.AcceptRanges

	useChunks := acceptRanges && size > cfg.ChunkSize && cfg.Concurrency > 1
	if useChunks {
		return e.downloadChunkedToFile(ctx, url, output, size, cfg)
	}

	var downloaded atomic.Int64
	onBytes := func(n int64) { downloaded.Add(n) }
	_, err = downloadFull(ctx, e.client, url, output, cfg.StaleTimeout, cfg.MaxFileSize, cfg.Headers, onBytes)
	return err
}

// downloadChunkedToFile downloads a URL using concurrent chunks to a local file.
func (e *Engine) downloadChunkedToFile(ctx context.Context, url, output string, size int64, cfg Config) error {
	chunks := planChunks(size, cfg.ChunkSize)
	dir := output + ".chunks"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	chunkCtx, cancelChunks := context.WithCancel(ctx)
	defer cancelChunks()

	sem := make(chan struct{}, cfg.Concurrency)
	var wg sync.WaitGroup
	errCh := make(chan error, len(chunks))

	for _, chunk := range chunks {
		wg.Add(1)
		go func(c ChunkInfo) {
			defer wg.Done()
			defer func() {
				if rec := recover(); rec != nil {
					cancelChunks()
					errCh <- fmt.Errorf("download: chunk worker panic: %v", rec)
				}
			}()
			select {
			case sem <- struct{}{}:
			case <-chunkCtx.Done():
				errCh <- chunkCtx.Err()
				return
			}
			defer func() { <-sem }()

			_, err := downloadChunk(chunkCtx, e.client, url, c, dir, cfg.StaleTimeout, cfg.Headers, nil)
			if err != nil {
				cancelChunks()
				errCh <- err
				return
			}
		}(chunk)
	}

	wg.Wait()
	close(errCh)
	if err := <-errCh; err != nil {
		return err
	}

	_, err := assembleChunks(dir, len(chunks), output, chunks...)
	return err
}

// runAudioConvert downloads a source file, then converts to target audio format.
func (e *Engine) runAudioConvert(ctx context.Context, id, url string, cfg Config) error {
	if !ffmpeg.Available() {
		return fmt.Errorf("convert: ffmpeg not found, required for audio conversion")
	}

	format := cfg.Format
	if format == "" {
		format = "mp3"
	}

	// Override extension in filename to target format.
	if cfg.Filename != "" {
		// Replace extension.
		if dot := strings.LastIndexByte(cfg.Filename, '.'); dot >= 0 {
			cfg.Filename = cfg.Filename[:dot+1] + format
		} else {
			cfg.Filename = cfg.Filename + "." + format
		}
	}

	output, err := e.resolveOutput(url, cfg)
	if err != nil {
		return err
	}
	// Ensure output has correct extension.
	if ext := media.ExtFromURL(output); ext != format {
		output = strings.TrimSuffix(output, "."+ext) + "." + format
	}

	if err := os.MkdirAll(cfg.OutputDir, 0o755); err != nil {
		return fmt.Errorf("create output dir: %w", err)
	}

	// Temp dir for source download.
	workDir := filepath.Join(cfg.OutputDir, ".convert_"+id)
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return fmt.Errorf("create convert workspace: %w", err)
	}
	defer os.RemoveAll(workDir)

	srcExt := media.ExtFromURL(url)
	if srcExt == "" {
		srcExt = "mp4"
	}
	srcPath := filepath.Join(workDir, "source."+srcExt)

	e.tracker.SetStatus(id, StatusDownloading)
	e.log.Info("download started", slog.String("task", id), slog.String("mode", "audio_convert"), slog.String("format", format))

	var downloaded atomic.Int64
	onBytes := func(n int64) {
		e.tracker.Update(id, downloaded.Add(n), 0)
	}

	if _, err := downloadFull(ctx, e.client, url, srcPath, cfg.StaleTimeout, cfg.MaxFileSize, cfg.Headers, onBytes); err != nil {
		return fmt.Errorf("source download: %w", err)
	}

	// Convert phase.
	e.tracker.SetStatus(id, StatusAssembling)

	if err := ffmpeg.Convert(ctx, ffmpeg.ConvertConfig{
		InputPath:  srcPath,
		OutputPath: output,
		Format:     format,
		AudioOnly:  true,
	}); err != nil {
		return fmt.Errorf("ffmpeg convert: %w", err)
	}

	// Report final size.
	if fi, err := os.Stat(output); err == nil {
		e.tracker.SetTotal(id, fi.Size(), 0)
		e.tracker.Update(id, fi.Size(), 0)
	}
	e.tracker.Complete(id, output)
	return nil
}

// probe issues a HEAD request to learn the size, range support, and filename.
func (e *Engine) probe(ctx context.Context, url string, cfg Config) (media.ProbeResult, error) {
	var opts []media.ProbeOption
	for k, v := range cfg.Headers {
		opts = append(opts, media.WithHeader(k, v))
	}
	return media.Probe(ctx, e.client, url, opts...)
}

// runSingle downloads as one stream and atomically renames into place.
func (e *Engine) runSingle(ctx context.Context, id, url, output string, size int64, cfg Config) error {
	e.tracker.SetTotal(id, size, 1)
	e.tracker.SetStatus(id, StatusDownloading)

	part := output + ".part"
	var downloaded atomic.Int64
	onBytes := func(n int64) {
		e.tracker.Update(id, downloaded.Add(n), 0)
	}

	if _, err := downloadFull(ctx, e.client, url, part, cfg.StaleTimeout, cfg.MaxFileSize, cfg.Headers, onBytes); err != nil {
		os.Remove(part)
		return err
	}

	if err := os.Rename(part, output); err != nil {
		return fmt.Errorf("rename: %w", err)
	}
	e.tracker.Update(id, downloaded.Load(), 1)
	e.tracker.Complete(id, output)
	return nil
}

// runChunked downloads concurrent byte ranges, then assembles them.
func (e *Engine) runChunked(ctx context.Context, id, url, output string, size int64, cfg Config) error {
	chunks := planChunks(size, cfg.ChunkSize)
	e.tracker.SetTotal(id, size, len(chunks))
	e.tracker.SetStatus(id, StatusDownloading)

	dir := filepath.Join(cfg.OutputDir, ".dl_"+id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create chunk dir: %w", err)
	}
	defer os.RemoveAll(dir)

	var downloaded atomic.Int64
	var chunksDone atomic.Int64
	onBytes := func(n int64) {
		e.tracker.Update(id, downloaded.Add(n), int(chunksDone.Load()))
	}

	// Cancel all chunks on first error.
	chunkCtx, cancelChunks := context.WithCancel(ctx)
	defer cancelChunks()

	// Auto-escalating concurrency: start at cfg.Concurrency, ramp up to cfg.MaxConcurrency.
	// Use a token pool — workers take a token to start, return when done.
	tokens := make(chan struct{}, cfg.MaxConcurrency)
	for i := 0; i < cfg.Concurrency; i++ {
		tokens <- struct{}{}
	}

	// Escalator: after every 2 successful chunks, add a token (up to max).
	// Driven by the chunk completion callback instead of a polling goroutine.
	escalateThreshold := int64(2)
	var lastEscalated atomic.Int64

	var wg sync.WaitGroup
	errCh := make(chan error, len(chunks))
	strategy := DefaultStrategy()

	for _, chunk := range chunks {
		wg.Add(1)
		go func(c ChunkInfo) {
			defer wg.Done()
			defer func() {
				if rec := recover(); rec != nil {
					cancelChunks()
					errCh <- fmt.Errorf("download: chunk %d worker panic: %v", c.Index, rec)
				}
			}()
			// Acquire token (blocks until a slot is available).
			select {
			case <-tokens:
			case <-chunkCtx.Done():
				errCh <- chunkCtx.Err()
				return
			}
			// Return token when done.
			defer func() {
				select {
				case tokens <- struct{}{}:
				default:
				}
			}()

			_, err := WithRetries(chunkCtx, strategy, func() (int64, error) {
				return downloadChunk(chunkCtx, e.client, url, c, dir, cfg.StaleTimeout, cfg.Headers, onBytes)
			}, isRetryable)
			if err != nil {
				cancelChunks() // stop other chunks
				errCh <- fmt.Errorf("chunk %d: %w", c.Index, err)
				return
			}
			done := chunksDone.Add(1)
			e.tracker.Update(id, downloaded.Load(), int(done))

			// Callback-driven escalation: after every N completed chunks,
			// try to add a concurrency token (up to MaxConcurrency).
			if done > 0 && done/escalateThreshold > lastEscalated.Load() {
				lastEscalated.Store(done / escalateThreshold)
				select {
				case tokens <- struct{}{}:
				default:
				}
			}
		}(chunk)
	}

	wg.Wait()
	close(errCh)
	if err := <-errCh; err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	e.tracker.SetStatus(id, StatusAssembling)
	part := output + ".part"
	if _, err := assembleChunks(dir, len(chunks), part, chunks...); err != nil {
		os.Remove(part)
		return fmt.Errorf("assemble: %w", err)
	}
	if err := os.Rename(part, output); err != nil {
		return fmt.Errorf("rename: %w", err)
	}

	e.tracker.Complete(id, output)
	return nil
}

// resolveOutput computes a safe output path from the URL or explicit filename.
func (e *Engine) resolveOutput(url string, cfg Config) (string, error) {
	name := cfg.Filename
	if name == "" {
		name = filenameFromURL(url)
	}
	return security.SafePath(cfg.OutputDir, name)
}

// planChunks splits a total size into contiguous byte ranges.
func planChunks(size, chunkSize int64) []ChunkInfo {
	var chunks []ChunkInfo
	idx := 0
	for start := int64(0); start < size; start += chunkSize {
		end := start + chunkSize - 1
		if end >= size {
			end = size - 1
		}
		chunks = append(chunks, ChunkInfo{Index: idx, Start: start, End: end})
		idx++
	}
	return chunks
}

// filenameFromURL derives a filename from a URL path, defaulting to "download".
// The result is sanitized through security.SafeFilename.
func filenameFromURL(url string) string {
	clean := url
	if i := strings.IndexByte(clean, '?'); i >= 0 {
		clean = clean[:i]
	}
	if i := strings.LastIndexByte(clean, '/'); i >= 0 {
		clean = clean[i+1:]
	}
	if clean == "" {
		return "download"
	}
	safe, err := security.SafeFilename(clean)
	if err != nil {
		return "download"
	}
	return safe
}

// isRetryable reports whether a chunk error is worth retrying.
func isRetryable(err error) bool {
	if err == nil {
		return false
	}
	if strings.Contains(err.Error(), "status 4") {
		return false // 4xx client errors won't fix themselves
	}
	return true
}

// CleanupOrphaned removes leftover .dl_* dirs and .part files from a directory.
func CleanupOrphaned(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".dl_") || strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".part.tmp") {
			if err := os.RemoveAll(filepath.Join(dir, name)); err == nil {
				removed++
			}
		}
	}
	return removed, nil
}
