package download

import (
	"fmt"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// ProgressEvent represents the current state of a download task.
type ProgressEvent struct {
	TaskID     string  `json:"task_id"`
	Downloaded int64   `json:"downloaded"`
	TotalSize  int64   `json:"total_size"`
	Speed      float64 `json:"speed_bps"`
	ChunksDone int     `json:"chunks_done"`
	Status     Status  `json:"status"`
}

// trackerEntry holds a task and its rate state.
// Uses atomic values for frequently updated fields to reduce lock contention.
type trackerEntry struct {
	task         Task
	downloaded   atomic.Int64  // atomic: updated frequently by chunks
	chunksDone   atomic.Int32  // atomic: updated frequently by chunks
	status       atomic.Int32  // atomic: status as int32
	lastBytes    atomic.Int64  // atomic: for speed calculation
	lastTime     time.Time
	speed        float64
	mu           sync.Mutex // only for speed calculation and time updates
}

// ProgressTracker stores task state and evicts old tasks.
type ProgressTracker struct {
	mu      sync.RWMutex
	entries map[string]*trackerEntry
}

// NewTracker creates an empty progress tracker.
func NewTracker() *ProgressTracker {
	return &ProgressTracker{entries: make(map[string]*trackerEntry)}
}

// Register adds a new task to the tracker.
func (t *ProgressTracker) Register(task Task) {
	e := &trackerEntry{
		task:     task,
		lastTime: time.Now(),
	}
	e.downloaded.Store(0)
	e.chunksDone.Store(0)
	e.status.Store(statusToInt(task.Status))
	e.lastBytes.Store(0)

	t.mu.Lock()
	t.entries[task.ID] = e
	t.mu.Unlock()
}

// Update records new progress for a task.
// Uses atomic operations to avoid lock contention.
func (t *ProgressTracker) Update(id string, downloaded int64, chunksDone int) {
	t.mu.RLock()
	e, ok := t.entries[id]
	t.mu.RUnlock()
	if !ok {
		return
	}

	// Atomic updates - no lock needed
	e.downloaded.Store(downloaded)
	e.chunksDone.Store(int32(chunksDone))
	e.status.Store(statusToInt(StatusDownloading))

	// Update sync fields (task struct) with lock
	e.task.Downloaded = downloaded
	e.task.ChunksDone = chunksDone
	e.task.Status = StatusDownloading

	// Speed calculation with minimal lock
	e.mu.Lock()
	now := time.Now()
	lastBytes := e.lastBytes.Load()
	if dt := now.Sub(e.lastTime).Seconds(); dt > 0 {
		instSpeed := float64(downloaded-lastBytes) / dt
		if e.speed == 0 {
			e.speed = instSpeed
		} else {
			// Exponential moving average to smooth the reported speed.
			e.speed = 0.7*e.speed + 0.3*instSpeed
		}
	}
	e.lastBytes.Store(downloaded)
	e.lastTime = now
	e.mu.Unlock()
}

// SetTotal records the total size and chunk count once known.
func (t *ProgressTracker) SetTotal(id string, total int64, chunksTotal int) {
	t.mu.RLock()
	e, ok := t.entries[id]
	t.mu.RUnlock()
	if ok {
		e.task.TotalSize = total
		e.task.ChunksTotal = chunksTotal
	}
}

// SetStatus updates a task's status.
func (t *ProgressTracker) SetStatus(id string, status Status) {
	t.mu.RLock()
	e, ok := t.entries[id]
	t.mu.RUnlock()
	if ok {
		e.status.Store(statusToInt(status))
		e.task.Status = status
	}
}

// Complete marks a task as completed.
func (t *ProgressTracker) Complete(id, outputPath string) {
	t.finish(id, StatusCompleted, outputPath, "")
}

// Fail marks a task as failed with an error message.
func (t *ProgressTracker) Fail(id, errMsg string) {
	t.finish(id, StatusFailed, "", errMsg)
}

// Cancel marks a task as cancelled. Returns an error if the task is unknown.
func (t *ProgressTracker) Cancel(id string) error {
	t.mu.RLock()
	_, ok := t.entries[id]
	t.mu.RUnlock()
	if !ok {
		return fmt.Errorf("task not found: %s", id)
	}
	t.finish(id, StatusCancelled, "", "")
	return nil
}

// finish applies a terminal status to a task.
func (t *ProgressTracker) finish(id string, status Status, outputPath, errMsg string) {
	t.mu.RLock()
	e, ok := t.entries[id]
	t.mu.RUnlock()
	if !ok {
		return
	}
	
	e.status.Store(statusToInt(status))
	e.task.Status = status
	e.task.CompletedAt = time.Now()
	if outputPath != "" {
		// Store only the base filename — never expose absolute server paths
		// in API responses (the file handler resolves base→full internally).
		e.task.OutputPath = filepath.Base(outputPath)
	}
	if errMsg != "" {
		e.task.Error = errMsg
	}
}

// GetTask returns a copy of a task's current state.
// Uses atomic reads for frequently updated fields.
func (t *ProgressTracker) GetTask(id string) (Task, bool) {
	t.mu.RLock()
	e, ok := t.entries[id]
	t.mu.RUnlock()
	if !ok {
		return Task{}, false
	}
	
	// Return task with atomic values for consistency
	task := e.task
	task.Downloaded = e.downloaded.Load()
	task.ChunksDone = int(e.chunksDone.Load())
	task.Status = intToStatus(e.status.Load())
	return task, true
}

// DownloadStats holds aggregate download statistics for the health endpoint.
type DownloadStats struct {
	Active    int     `json:"active"`
	Queued    int     `json:"queued"`
	Completed int     `json:"completed"`
	Failed    int     `json:"failed"`
	TotalDone int     `json:"total_done"`
	SpeedBPS  float64 `json:"speed_bps"`
}

// Stats returns aggregate download statistics.
func (t *ProgressTracker) Stats() DownloadStats {
	t.mu.RLock()
	defer t.mu.RUnlock()

	var s DownloadStats
	for _, e := range t.entries {
		status := intToStatus(e.status.Load())
		switch status {
		case StatusDownloading, StatusAssembling:
			s.Active++
			e.mu.Lock()
			s.SpeedBPS += e.speed
			e.mu.Unlock()
		case StatusQueued:
			s.Queued++
		case StatusCompleted:
			s.Completed++
		case StatusFailed:
			s.Failed++
		}
	}
	s.TotalDone = s.Completed + s.Failed
	return s
}

// EvictExpired removes terminal tasks older than ttl. Returns the count evicted.
func (t *ProgressTracker) EvictExpired(ttl time.Duration) int {
	t.mu.Lock()
	defer t.mu.Unlock()

	cutoff := time.Now().Add(-ttl)
	evicted := 0
	for id, e := range t.entries {
		status := intToStatus(e.status.Load())
		if status.IsTerminal() && !e.task.CompletedAt.IsZero() && e.task.CompletedAt.Before(cutoff) {
			delete(t.entries, id)
			evicted++
		}
	}
	return evicted
}

// EvictOverflow keeps the tracker under max entries by removing the oldest
// completed tasks first. Returns the count evicted.
func (t *ProgressTracker) EvictOverflow(max int) int {
	t.mu.Lock()
	defer t.mu.Unlock()

	if len(t.entries) <= max {
		return 0
	}

	type ref struct {
		id   string
		when time.Time
	}
	var terminal []ref
	for id, e := range t.entries {
		status := intToStatus(e.status.Load())
		if status.IsTerminal() {
			terminal = append(terminal, ref{id: id, when: e.task.CompletedAt})
		}
	}
	sort.Slice(terminal, func(i, j int) bool {
		return terminal[i].when.Before(terminal[j].when)
	})

	evicted := 0
	for _, r := range terminal {
		if len(t.entries) <= max {
			break
		}
		delete(t.entries, r.id)
		evicted++
	}
	return evicted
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
