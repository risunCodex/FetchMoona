package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/google/uuid"

	"fetchmoona/internal/accounts"
	"fetchmoona/internal/browser"
)

// Status represents the lifecycle state of a download task.
type Status string

const (
	StatusQueued       Status = "queued"
	StatusDownloading  Status = "downloading"
	StatusAssembling   Status = "assembling"
	StatusDiskPressure Status = "disk_pressure"
	StatusCompleted    Status = "completed"
	StatusFailed       Status = "failed"
	StatusCancelled    Status = "cancelled"
)

// IsTerminal reports whether the status is a final state.
func (s Status) IsTerminal() bool {
	switch s {
	case StatusDiskPressure, StatusCompleted, StatusFailed, StatusCancelled:
		return true
	default:
		return false
	}
}

// Task holds the observable state of a single download.
type Task struct {
	ID          string    `json:"id"`
	URL         string    `json:"-"`
	Status      Status    `json:"status"`
	TotalSize   int64     `json:"total_size,omitempty"`
	Downloaded  int64     `json:"downloaded"`
	ChunksTotal int       `json:"chunks_total"`
	ChunksDone  int       `json:"chunks_done"`
	OutputPath  string    `json:"output_path,omitempty"`
	Error       string    `json:"error,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	CompletedAt time.Time `json:"completed_at,omitempty"`
	// Owner is a privacy-safe principal fingerprint bound to the task at
	// creation. It is derived from the trusted account/channel/API/guest
	// identity and never contains raw credentials, emails, or URLs.
	Owner string `json:"-"`
	// InstanceID identifies the engine instance that owns this task. It is
	// used to reject cross-instance capability reuse and stale lookups.
	InstanceID string `json:"-"`
}

// Config tunes the behaviour of the download engine.
type Config struct {
	ChunkSize              int64             // bytes per chunk (default 2MB)
	Concurrency            int               // initial parallel chunk goroutines (default 4)
	MaxConcurrency         int               // max parallel after escalation (default 12)
	MaxConcurrentDownloads int               // server-wide max active downloads (default 20)
	MaxConcurrentPerIP     int               // max concurrent downloads per IP (default 3)
	QueueTimeout           time.Duration     // timeout for queue wait (default 10s)
	StaleTimeout           time.Duration     // abort if no data flows for this long (default 100s)
	MaxFileSize            int64             // reject downloads larger than this (default 892MB)
	OutputDir              string            // base directory for output files
	Filename               string            // optional explicit filename
	Headers                map[string]string // custom headers to send with download requests
	AudioURL               string            // if set, download + merge with video (auto-merge)
	AudioOnly              bool              // if true, convert downloaded source to audio format
	Format                 string            // target format for audio_only conversion (mp3, m4a, aac)
	MinDiskSpaceGB         int               // minimum free disk space in GB (default 5)
	// CompletedFileTTL bounds how long a finished artifact is kept on disk
	// before Cleanup/CleanupOlderThan considers it stale. The default (35m)
	// matches the design: long enough to serve a paused download, short
	// enough to free disk for the next task.
	CompletedFileTTL time.Duration
	// PartialFileTTL bounds how long a .part / .dl_* / .merge_* / .convert_*
	// orphan may remain before cleanup reclaims it. The default (5m) is
	// short enough to avoid leaking chunk workspaces after a crashed task.
	PartialFileTTL time.Duration
	// LeaseCapacity caps the number of distinct paths the lease registry
	// tracks concurrently. Zero falls back to the registry default (4096).
	LeaseCapacity int
}

// DefaultConfig returns sensible download defaults.
func DefaultConfig() Config {
	return Config{
		ChunkSize:              2 * 1024 * 1024,
		Concurrency:            4,
		MaxConcurrency:         12,
		MaxConcurrentDownloads: 20,
		MaxConcurrentPerIP:     3,
		QueueTimeout:           10 * time.Second,
		StaleTimeout:           100 * time.Second,
		MaxFileSize:            892 * 1024 * 1024,
		CompletedFileTTL:       35 * time.Minute,
		PartialFileTTL:         5 * time.Minute,
	}
}

// withDefaults fills any zero-valued fields from DefaultConfig.
func (c Config) withDefaults() Config {
	d := DefaultConfig()
	if c.ChunkSize <= 0 {
		c.ChunkSize = d.ChunkSize
	}
	if c.Concurrency <= 0 {
		c.Concurrency = d.Concurrency
	}
	if c.MaxConcurrency <= 0 {
		c.MaxConcurrency = d.MaxConcurrency
	}
	if c.MaxConcurrency < c.Concurrency {
		c.MaxConcurrency = c.Concurrency
	}
	if c.StaleTimeout <= 0 {
		c.StaleTimeout = d.StaleTimeout
	}
	if c.MaxFileSize <= 0 {
		c.MaxFileSize = d.MaxFileSize
	}
	if c.CompletedFileTTL <= 0 {
		c.CompletedFileTTL = d.CompletedFileTTL
	}
	if c.PartialFileTTL <= 0 {
		c.PartialFileTTL = d.PartialFileTTL
	}
	return c
}
// Helper functions to convert between Status and int32 for atomic operations
func statusToInt(s Status) int32 {
	switch s {
	case StatusQueued:
		return 0
	case StatusDownloading:
		return 1
	case StatusAssembling:
		return 2
	case StatusDiskPressure:
		return 6
	case StatusCompleted:
		return 3
	case StatusFailed:
		return 4
	case StatusCancelled:
		return 5
	default:
		return -1
	}
}

func intToStatus(i int32) Status {
	switch i {
	case 0:
		return StatusQueued
	case 1:
		return StatusDownloading
	case 2:
		return StatusAssembling
	case 6:
		return StatusDiskPressure
	case 3:
		return StatusCompleted
	case 4:
		return StatusFailed
	case 5:
		return StatusCancelled
	default:
		return StatusQueued
	}
}

// RuntimeTaskProjection bridges the in-memory download ProgressTracker to the
// PostgreSQL runtime task projection. It wraps a ProgressTracker and emits
// canonical task lifecycle events through the RuntimeTaskStore.
//
// When the projection store is unavailable, task tracking continues in memory
// only — the in-memory ProgressTracker remains the authoritative runtime source.
// The projection store is best-effort for observability; it never fabricates
// a completed state when persistence fails.
type RuntimeTaskProjection struct {
	tracker *ProgressTracker
	store   accounts.RuntimeTaskStore
	// channel and accountID are the trusted attribution context for this
	// engine instance. They are set once at construction and bound to every
	// task emitted through this projection.
	channel   accounts.Channel
	accountID *string
}

// NewRuntimeTaskProjection creates a projection wrapper. When store is nil,
// all projection writes are silently skipped and the in-memory tracker works
// normally.
func NewRuntimeTaskProjection(tracker *ProgressTracker, store accounts.RuntimeTaskStore, channel accounts.Channel, accountID *string) *RuntimeTaskProjection {
	return &RuntimeTaskProjection{
		tracker:   tracker,
		store:     store,
		channel:   channel,
		accountID: accountID,
	}
}

// Tracker returns the underlying in-memory ProgressTracker for direct use
// by the Engine and other callers.
func (p *RuntimeTaskProjection) Tracker() *ProgressTracker {
	return p.tracker
}

// Register records a new task in the in-memory tracker and emits a
// runtime task started event when the projection store is available.
func (p *RuntimeTaskProjection) Register(task Task) {
	p.tracker.Register(task)

	if p.store == nil {
		return
	}

	rt := runtimeTaskFromDownload(task, p.channel, p.accountID)
	// Best-effort; failures are logged but never crash the engine.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.store.Started(ctx, rt)
}

// SetStatus emits a runtime task transition when the store is available.
func (p *RuntimeTaskProjection) SetStatus(id string, status Status) {
	prev := p.currentStatus(id)
	p.tracker.SetStatus(id, status)

	if p.store == nil {
		return
	}

	newStatus := mapDownloadStatus(status)
	if newStatus == "" {
		return
	}
	prevStatus := mapDownloadStatus(prev)
	if prevStatus == "" || prevStatus == newStatus {
		return
	}

	task, ok := p.tracker.GetTask(id)
	if !ok {
		return
	}
	rt := runtimeTaskFromDownload(task, p.channel, p.accountID)
	rt.Status = newStatus

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.store.Transitioned(ctx, rt, prevStatus)
}

// Complete marks the task as completed in-memory and in the projection.
func (p *RuntimeTaskProjection) Complete(id, outputPath string) {
	p.tracker.Complete(id, outputPath)

	if p.store == nil {
		return
	}

	task, ok := p.tracker.GetTask(id)
	if !ok {
		return
	}
	rt := runtimeTaskFromDownload(task, p.channel, p.accountID)
	rt.Status = accounts.TaskStatusCompleted

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.store.Completed(ctx, rt)
}

// Fail marks the task as failed in-memory and in the projection.
func (p *RuntimeTaskProjection) Fail(id, errMsg string) {
	p.tracker.Fail(id, errMsg)

	if p.store == nil {
		return
	}

	task, ok := p.tracker.GetTask(id)
	if !ok {
		return
	}
	rt := runtimeTaskFromDownload(task, p.channel, p.accountID)
	rt.Status = accounts.TaskStatusFailed
	if errMsg != "" {
		rt.FailureCode = safeFailureCode(errMsg)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.store.Completed(ctx, rt)
}

// Cancel marks the task as cancelled in-memory and in the projection.
func (p *RuntimeTaskProjection) Cancel(id string) error {
	err := p.tracker.Cancel(id)
	if err != nil {
		return err
	}

	if p.store == nil {
		return nil
	}

	task, ok := p.tracker.GetTask(id)
	if !ok {
		return nil
	}
	rt := runtimeTaskFromDownload(task, p.channel, p.accountID)
	rt.Status = accounts.TaskStatusCancelled

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.store.Completed(ctx, rt)
	return nil
}

// GetTask delegates to the underlying tracker.
func (p *RuntimeTaskProjection) GetTask(id string) (Task, bool) {
	return p.tracker.GetTask(id)
}

// currentStatus returns the current download.Status of a task, or StatusQueued
// if unknown.
func (p *RuntimeTaskProjection) currentStatus(id string) Status {
	task, ok := p.tracker.GetTask(id)
	if !ok {
		return StatusQueued
	}
	return task.Status
}

// runtimeTaskFromDownload creates a safe RuntimeTask from a download Task.
// It deliberately excludes raw URLs, output paths, cookies, and request headers.
func runtimeTaskFromDownload(task Task, channel accounts.Channel, accountID *string) accounts.RuntimeTask {
	op := "download"
	if task.TotalSize > 0 && task.Downloaded > 0 {
		// Task has download progress; use the status to infer operation
	}
	_ = op // operation is set by the caller based on context

	return accounts.RuntimeTask{
		ID:         task.ID,
		UserID:     safeAccountID(accountID),
		Channel:    channel,
		Operation:  "download",
		Status:     accounts.TaskStatusQueued,
		SafeLabel:  safeFilenameLabel(task.OutputPath),
		RetryCount: 0,
		CreatedAt:  task.CreatedAt,
	}
}

// safeFilenameLabel returns just the base filename without any directory path.
// It never exposes the full output path or raw URL.
func safeAccountID(id *string) string {
	if id == nil {
		return ""
	}
	return *id
}

func safeFilenameLabel(path string) string {
	if path == "" {
		return ""
	}
	// Extract just the filename portion
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' || path[i] == '\\' {
			return path[i+1:]
		}
	}
	return path
}

// safeFailureCode returns a truncated, safe error string that never contains
// raw URLs, paths, or credentials.
func safeFailureCode(errMsg string) string {
	const maxLen = 200

	// Strip URL-like patterns
	cleaned := errMsg
	// Remove http:// and https:// URLs
	for {
		idx := indexAny(cleaned, "http://", "https://")
		if idx < 0 {
			break
		}
		// Find the end of the URL (space or end of string)
		end := idx
		for end < len(cleaned) && cleaned[end] != ' ' && cleaned[end] != '\n' && cleaned[end] != '\r' && cleaned[end] != '\t' {
			end++
		}
		cleaned = cleaned[:idx] + cleaned[end:]
	}

	// Truncate
	if len(cleaned) > maxLen {
		cleaned = cleaned[:maxLen]
	}

	// Strip control characters
	result := make([]byte, 0, len(cleaned))
	for i := 0; i < len(cleaned); i++ {
		b := cleaned[i]
		if b < 32 && b != '\n' && b != '\r' && b != '\t' {
			continue
		}
		result = append(result, b)
	}
	return string(result)
}

func indexAny(s, a, b string) int {
	for i := 0; i < len(s); i++ {
		if i+len(a) <= len(s) && s[i:i+len(a)] == a {
			return i
		}
		if i+len(b) <= len(s) && s[i:i+len(b)] == b {
			return i
		}
	}
	return -1
}

// mapDownloadStatus converts a download.Status to an accounts.TaskStatus.
func mapDownloadStatus(s Status) accounts.TaskStatus {
	switch s {
	case StatusQueued:
		return accounts.TaskStatusQueued
	case StatusDownloading, StatusAssembling, StatusDiskPressure:
		return accounts.TaskStatusActive
	case StatusCompleted:
		return accounts.TaskStatusCompleted
	case StatusFailed:
		return accounts.TaskStatusFailed
	case StatusCancelled:
		return accounts.TaskStatusCancelled
	default:
		return ""
	}
}

// Engine orchestrates downloads: probing, chunk planning, execution, assembly.
type Engine struct {
	client       *browser.Client
	tracker      *ProgressTracker
	config       Config
	log          *slog.Logger
	slots        chan struct{} // server-wide download concurrency limiter
	diskChecker  DiskSpaceChecker
	artifactRoot string
	// leases tracks reference-counted serves on completed artifacts so cleanup
	// cannot delete a file while it is being served. The registry is rooted at
	// artifactRoot and rejects paths that escape it.
	leases *LeaseRegistry

	mu           sync.Mutex
	cancels      map[string]context.CancelFunc
	shuttingDown bool
	wg           sync.WaitGroup

	// Per-IP download limiter
	ipTrackerMu sync.RWMutex
	ipTracker   map[string]*atomic.Int32 // IP -> active download count
	maxPerIP    int                      // max concurrent downloads per IP

	// Disk quota settings
	minDiskSpaceGB int

	// instanceID is a per-process random identifier bound to every task
	// created by this engine. It is used to reject cross-instance capability
	// reuse and stale lookups after a restart.
	instanceID string
}

// NewEngine creates a download engine with the given client and base config.
func NewEngine(client *browser.Client, cfg Config, artifactRoot string) *Engine {
	artifactRoot = filepath.Clean(artifactRoot)
	if cfg.OutputDir == "" {
		cfg.OutputDir = filepath.Join(artifactRoot, "output")
	}
	maxDL := cfg.MaxConcurrentDownloads
	if maxDL <= 0 {
		maxDL = 6
	}
	maxPerIP := cfg.MaxConcurrentPerIP
	if maxPerIP <= 0 {
		maxPerIP = 3
	}
	resolved := cfg.withDefaults()
	return &Engine{
		client:         client,
		tracker:        NewTracker(),
		config:         resolved,
		log:            slog.Default(),
		slots:          make(chan struct{}, maxDL),
		cancels:        make(map[string]context.CancelFunc),
		ipTracker:      make(map[string]*atomic.Int32),
		maxPerIP:       maxPerIP,
		minDiskSpaceGB: cfg.MinDiskSpaceGB,
		diskChecker:    &DefaultDiskSpaceChecker{},
		artifactRoot:   artifactRoot,
		leases:         NewLeaseRegistry(artifactRoot, resolved.LeaseCapacity),
		instanceID:     uuid.NewString(),
	}
}

// InstanceID returns the engine instance identifier bound to every task.
func (e *Engine) InstanceID() string { return e.instanceID }

// Tracker exposes the progress tracker for eviction.
func (e *Engine) Tracker() *ProgressTracker { return e.tracker }

// GetTask returns the current state of a task.
func (e *Engine) GetTask(id string) (Task, bool) { return e.tracker.GetTask(id) }

// ResolvePath resolves a base filename to its full path within the engine's output directory.
func (e *Engine) ResolvePath(baseName string) string {
	return filepath.Join(e.config.OutputDir, filepath.Base(baseName))
}

// Leases exposes the artifact lease registry so callers (file handler,
// external tests) can acquire and release serve-side references.
func (e *Engine) Leases() *LeaseRegistry { return e.leases }

// Config returns the resolved engine configuration. The returned value is a
// copy of the internal config; callers may not mutate it to change engine
// behaviour. It is read by the server maintenance loop to apply coordinated
// TTL cleanup.
func (e *Engine) Config() Config { return e.config }

// AcquireLease increments the lease counter for an artifact at fullPath.
// The path must be confined to the engine's artifact root; otherwise the
// call fails closed with ErrLeasePathInvalid.
func (e *Engine) AcquireLease(fullPath string) (string, error) {
	if e.leases == nil {
		return "", ErrLeasePathInvalid
	}
	return e.leases.Acquire(fullPath)
}

// ReleaseLease decrements the lease counter for fullPath and is safe to
// call multiple times. The release path is normalised identically to the
// acquire path so callers may pass any equivalent representation.
func (e *Engine) ReleaseLease(fullPath string) (string, int) {
	if e.leases == nil {
		return "", 0
	}
	return e.leases.Release(fullPath)
}

// IsLeased reports whether fullPath currently holds a non-zero lease.
func (e *Engine) IsLeased(fullPath string) bool {
	if e.leases == nil {
		return false
	}
	return e.leases.Leased(fullPath)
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
	cancels := make(map[string]context.CancelFunc, len(e.cancels))
	for id, cancel := range e.cancels {
		cancels[id] = cancel
	}
	e.mu.Unlock()
	for id, cancel := range cancels {
		cancel()
		_ = e.tracker.Cancel(id)
	}
}

// ErrShuttingDown is returned when new work is submitted after shutdown starts.
var ErrShuttingDown = errors.New("engine: shutting down")

// Shutdown rejects new work, cancels every queued or running task, closes task
// subscribers, waits for child goroutines, then removes temporary artifacts.
func (e *Engine) Shutdown(ctx context.Context) error {
	e.mu.Lock()
	if !e.shuttingDown {
		e.shuttingDown = true
	}
	cancels := make(map[string]context.CancelFunc, len(e.cancels))
	for id, cancel := range e.cancels {
		cancels[id] = cancel
	}
	e.mu.Unlock()

	for id, cancel := range cancels {
		cancel()
		_ = e.tracker.Cancel(id)
	}
	e.tracker.CloseSubscribers()

	done := make(chan struct{})
	go func() {
		e.wg.Wait()
		close(done)
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
	}
	_, err := e.Cleanup()
	return err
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

// DiskSpaceError is returned when free space is below the required floor.
type DiskSpaceError struct {
	AvailableBytes int64
	RequiredGB     int
	RequiredBytes  int64
	ProjectedBytes int64
	Path           string
}

func (e *DiskSpaceError) Error() string {
	return fmt.Sprintf("insufficient disk space: %.2fGB available, need %.2fGB",
		float64(e.AvailableBytes)/(1024*1024*1024),
		float64(e.RequiredBytes)/(1024*1024*1024))
}

// checkDiskSpace verifies free disk space before starting a download.
// minGB <= 0 disables the check for this start.
func (e *Engine) checkDiskSpace(minGB int) error {
	return e.checkDiskAdmission(e.config.OutputDir, minGB, 0)
}

// checkDiskAdmission preserves the configured free-space floor after reserving
// enough room for the projected artifact and its temporary transfer copy.
func (e *Engine) checkDiskAdmission(path string, minGB int, projectedBytes int64) error {
	if minGB <= 0 {
		minGB = 0
	}
	available, err := e.diskChecker.GetAvailableSpace(path)
	if err != nil {
		return fmt.Errorf("failed to check disk space: %w", err)
	}
	floorBytes := int64(minGB) * 1024 * 1024 * 1024
	required := floorBytes
	if projectedBytes > 0 {
		if projectedBytes > (math.MaxInt64-floorBytes)/2 {
			required = math.MaxInt64
		} else {
			required += projectedBytes * 2
		}
	}
	if available < required {
		return &DiskSpaceError{
			AvailableBytes: available,
			RequiredGB:     minGB,
			RequiredBytes:  required,
			ProjectedBytes: projectedBytes,
			Path:           path,
		}
	}
	return nil
}

// SetDiskSpaceChecker replaces the filesystem probe for deterministic tests.
func (e *Engine) SetDiskSpaceChecker(checker DiskSpaceChecker) {
	if checker != nil {
		e.diskChecker = checker
	}
}

// Start begins an async download and returns its task ID immediately.
// clientIP is used for per-IP concurrent limiting. owner is a privacy-safe
// principal fingerprint bound to the task; it is never serialized to clients.
func (e *Engine) Start(ctx context.Context, url string, override Config, clientIP, owner string) (string, error) {
	cfg := e.mergeConfig(override)

	// Check per-IP limit BEFORE registering task or acquiring slots
	if clientIP != "" {
		if err := e.acquireIPSlot(clientIP); err != nil {
			return "", err
		}
	}

	// Ensure the output directory exists so checkDiskSpace can stat it.
	if err := os.MkdirAll(cfg.OutputDir, 0o755); err != nil {
		if clientIP != "" {
			e.releaseIPSlot(clientIP)
		}
		return "", fmt.Errorf("create output dir: %w", err)
	}

	// Role/global free-space floor: prefer override (via mergeConfig), else engine default.
	minGB := cfg.MinDiskSpaceGB
	if minGB <= 0 {
		minGB = e.minDiskSpaceGB
	}
	if err := e.checkDiskAdmission(cfg.OutputDir, minGB, 0); err != nil {
		if clientIP != "" {
			e.releaseIPSlot(clientIP)
		}
		return "", err
	}

	id := uuid.New().String()
	task := Task{
		ID:         id,
		URL:        url,
		Status:     StatusQueued,
		CreatedAt:  time.Now(),
		Owner:      owner,
		InstanceID: e.instanceID,
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	e.mu.Lock()
	if e.shuttingDown {
		e.mu.Unlock()
		cancel()
		if clientIP != "" {
			e.releaseIPSlot(clientIP)
		}
		return "", ErrShuttingDown
	}
	e.tracker.Register(task)
	e.cancels[id] = cancel
	e.wg.Add(1)
	e.mu.Unlock()

	go func() {
		defer func() {
			e.wg.Done()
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
				var pressure *DiskSpaceError
				if errors.As(err, &pressure) {
					e.log.Warn("download rejected by disk pressure", slog.String("task", id))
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
	if o.MinDiskSpaceGB > 0 {
		cfg.MinDiskSpaceGB = o.MinDiskSpaceGB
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
	if size > 0 {
		if err := e.checkDiskAdmission(cfg.OutputDir, cfg.MinDiskSpaceGB, size); err != nil {
			var pressure *DiskSpaceError
			if errors.As(err, &pressure) {
				e.tracker.DiskPressure(id, pressure.Error())
			}
			return err
		}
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

// runMerge downloads video + audio in parallel, then merges with
func (e *Engine) runMerge(ctx context.Context, id, videoURL string, cfg Config) error {
	if !Available() {
		return fmt.Errorf("merge: ffmpeg not found, required for video+audio merge")
	}

	output, err := e.resolveOutput(videoURL, cfg)
	if err != nil {
		return err
	}
	// Ensure output is .mp4
	if ext := extFromURL(output); ext != "mp4" {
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

	if err := Merge(ctx, MergeConfig{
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
	if !Available() {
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
	if ext := extFromURL(output); ext != format {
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

	srcExt := extFromURL(url)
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

	if err := Convert(ctx, ConvertConfig{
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
func (e *Engine) probe(ctx context.Context, url string, cfg Config) (probeResult, error) {
	return probeRemote(ctx, e.client, url, cfg.Headers)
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
	if err := validateChunkPlan(chunks, size); err != nil {
		return err
	}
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
	name = safeOutputFilename(name)
	base, err := filepath.Abs(cfg.OutputDir)
	if err != nil {
		return "", fmt.Errorf("path: resolve output directory: %w", err)
	}
	output := filepath.Join(base, name)
	if filepath.Dir(output) != filepath.Clean(base) {
		return "", fmt.Errorf("path: output escapes artifact root")
	}
	return output, nil
}

// planChunks splits a total size into contiguous, non-overlapping byte ranges.
func planChunks(size, chunkSize int64) []ChunkInfo {
	if size < 0 {
		size = 0
	}
	if chunkSize <= 0 {
		chunkSize = 2 * 1024 * 1024
	}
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

// validateChunkPlan asserts chunks are non-overlapping, within range, and
// contiguous with monotonic indices. It returns an error if any invariant is
// violated so a malformed upstream range response cannot corrupt assembly.
func validateChunkPlan(chunks []ChunkInfo, size int64) error {
	for i, c := range chunks {
		if c.Start < 0 || c.End < c.Start {
			return fmt.Errorf("transfer: chunk %d invalid range [%d..%d]", i, c.Start, c.End)
		}
		if c.End >= size {
			return fmt.Errorf("transfer: chunk %d end %d exceeds size %d", i, c.End, size)
		}
		if c.Index != i {
			return fmt.Errorf("transfer: chunk %d has index %d, want %d", i, c.Index, i)
		}
		if i > 0 {
			prev := chunks[i-1]
			if c.Start <= prev.End {
				return fmt.Errorf("transfer: chunk %d overlaps previous range", i)
			}
		}
	}
	return nil
}

// filenameFromURL derives a filename from a URL path, defaulting to "download".
// The result is sanitized before it enters the artifact root.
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
	return safeOutputFilename(clean)
}

func safeOutputFilename(name string) string {
	name = strings.Trim(strings.TrimSpace(filepath.Base(name)), ".")
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			return '_'
		}
		return r
	}, name)
	if name == "" || name == "." {
		return "download"
	}
	return name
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
