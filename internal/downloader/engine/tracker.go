package engine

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
	task       Task
	downloaded atomic.Int64 // atomic: updated frequently by chunks
	chunksDone atomic.Int32 // atomic: updated frequently by chunks
	status     atomic.Int32 // atomic: status as int32
	lastBytes  atomic.Int64 // atomic: for speed calculation
	lastTime   time.Time
	speed      float64
	mu         sync.Mutex // only for speed calculation and time updates
}

// ProgressTracker stores task state and evicts old tasks.
type ProgressTracker struct {
	mu      sync.RWMutex
	entries map[string]*trackerEntry
	hub     *TaskSubscriberHub
}

// NewTracker creates an empty progress tracker.
func NewTracker() *ProgressTracker {
	return &ProgressTracker{entries: make(map[string]*trackerEntry), hub: NewSubscriberHub()}
}

// Subscribe returns a task-scoped subscription seeded with the current state.
func (t *ProgressTracker) Subscribe(id string) (*TaskSubscription, error) {
	task, ok := t.GetTask(id)
	if !ok {
		return nil, fmt.Errorf("tracker: task not found: %s", id)
	}
	return t.hub.Subscribe(id, task)
}

// Unsubscribe drops every subscriber for a task.
func (t *ProgressTracker) Unsubscribe(id string) {
	t.hub.Unsubscribe(id)
}

// CloseSubscribers terminates every active task subscription during shutdown.
func (t *ProgressTracker) CloseSubscribers() {
	t.hub.CloseAll()
}

// publish emits the current snapshot to all subscribers of id.
func (t *ProgressTracker) publish(id string) {
	task, ok := t.GetTask(id)
	if !ok {
		return
	}
	t.hub.Publish(id, task)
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
func (t *ProgressTracker) Update(id string, downloaded int64, chunksDone int) {
	t.mu.RLock()
	e, ok := t.entries[id]
	t.mu.RUnlock()
	if !ok {
		return
	}

	e.downloaded.Store(downloaded)
	e.chunksDone.Store(int32(chunksDone))
	e.status.Store(statusToInt(StatusDownloading))

	e.task.Downloaded = downloaded
	e.task.ChunksDone = chunksDone
	e.task.Status = StatusDownloading

	e.mu.Lock()
	now := time.Now()
	lastBytes := e.lastBytes.Load()
	if dt := now.Sub(e.lastTime).Seconds(); dt > 0 {
		instSpeed := float64(downloaded-lastBytes) / dt
		if e.speed == 0 {
			e.speed = instSpeed
		} else {
			e.speed = 0.7*e.speed + 0.3*instSpeed
		}
	}
	e.lastBytes.Store(downloaded)
	e.lastTime = now
	e.mu.Unlock()

	t.publish(id)
}

// SetTotal records the total size and chunk count once known.
func (t *ProgressTracker) SetTotal(id string, total int64, chunksTotal int) {
	t.mu.RLock()
	e, ok := t.entries[id]
	t.mu.RUnlock()
	if ok {
		e.task.TotalSize = total
		e.task.ChunksTotal = chunksTotal
		t.publish(id)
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
		t.publish(id)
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

// DiskPressure terminates a task with a typed resource-pressure status.
func (t *ProgressTracker) DiskPressure(id, errMsg string) {
	t.finish(id, StatusDiskPressure, "", errMsg)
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
		e.task.OutputPath = filepath.Base(outputPath)
	}
	if errMsg != "" {
		e.task.Error = errMsg
	}
	t.publish(id)
}

// GetTask returns a copy of a task's current state.
func (t *ProgressTracker) GetTask(id string) (Task, bool) {
	t.mu.RLock()
	e, ok := t.entries[id]
	t.mu.RUnlock()
	if !ok {
		return Task{}, false
	}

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

// EvictExpired removes terminal tasks older than ttl and closes their subscribers.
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
	if evicted > 0 {
		for id := range t.entries {
			t.hub.Unsubscribe(id)
		}
	}
	return evicted
}

// EvictOverflow keeps the tracker under max entries by removing the oldest completed tasks first.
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
	if evicted > 0 {
		for id := range t.entries {
			t.hub.Unsubscribe(id)
		}
	}
	return evicted
}
