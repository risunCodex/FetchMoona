package download

import (
	"fmt"
	"sort"
	"sync"
	"time"
)

// ProgressEvent is broadcast to subscribers as a download advances.
type ProgressEvent struct {
	TaskID     string  `json:"task_id"`
	Downloaded int64   `json:"downloaded"`
	TotalSize  int64   `json:"total_size"`
	Speed      float64 `json:"speed_bps"`
	ChunksDone int     `json:"chunks_done"`
	Status     Status  `json:"status"`
}

// trackerEntry holds a task plus its live subscribers and rate state.
type trackerEntry struct {
	task        Task
	subscribers []chan ProgressEvent
	lastBytes   int64
	lastTime    time.Time
	speed       float64
}

// ProgressTracker stores task state, broadcasts progress, and evicts old tasks.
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
	t.mu.Lock()
	defer t.mu.Unlock()
	t.entries[task.ID] = &trackerEntry{
		task:     task,
		lastTime: time.Now(),
	}
}

// Update records new progress and broadcasts an event to subscribers.
func (t *ProgressTracker) Update(id string, downloaded int64, chunksDone int) {
	t.mu.Lock()
	e, ok := t.entries[id]
	if !ok {
		t.mu.Unlock()
		return
	}

	now := time.Now()
	if dt := now.Sub(e.lastTime).Seconds(); dt > 0 {
		instSpeed := float64(downloaded-e.lastBytes) / dt
		if e.speed == 0 {
			e.speed = instSpeed
		} else {
			// Exponential moving average to smooth the reported speed.
			e.speed = 0.7*e.speed + 0.3*instSpeed
		}
	}
	e.lastBytes = downloaded
	e.lastTime = now

	e.task.Downloaded = downloaded
	e.task.ChunksDone = chunksDone
	e.task.Status = StatusDownloading

	event := t.eventLocked(e)
	t.mu.Unlock()

	t.broadcast(id, event)
}

// SetTotal records the total size and chunk count once known.
func (t *ProgressTracker) SetTotal(id string, total int64, chunksTotal int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if e, ok := t.entries[id]; ok {
		e.task.TotalSize = total
		e.task.ChunksTotal = chunksTotal
	}
}

// SetStatus updates a task's status and broadcasts the change.
func (t *ProgressTracker) SetStatus(id string, status Status) {
	t.mu.Lock()
	e, ok := t.entries[id]
	if !ok {
		t.mu.Unlock()
		return
	}
	e.task.Status = status
	event := t.eventLocked(e)
	t.mu.Unlock()
	t.broadcast(id, event)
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

// finish applies a terminal status, broadcasts a final event, and closes subs.
func (t *ProgressTracker) finish(id string, status Status, outputPath, errMsg string) {
	t.mu.Lock()
	e, ok := t.entries[id]
	if !ok {
		t.mu.Unlock()
		return
	}
	e.task.Status = status
	e.task.CompletedAt = time.Now()
	if outputPath != "" {
		e.task.OutputPath = outputPath
	}
	if errMsg != "" {
		e.task.Error = errMsg
	}
	event := t.eventLocked(e)
	subs := e.subscribers
	e.subscribers = nil
	t.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- event:
		default:
		}
		close(ch)
	}
}

// maxSubscribers is the maximum number of concurrent subscribers per task.
const maxSubscribers = 10

// Subscribe returns a channel that receives progress events for a task.
// The channel is closed when the task reaches a terminal state.
// Returns a closed channel if the subscriber limit is reached.
func (t *ProgressTracker) Subscribe(id string) <-chan ProgressEvent {
	ch := make(chan ProgressEvent, 16)
	t.mu.Lock()
	defer t.mu.Unlock()

	e, ok := t.entries[id]
	if !ok {
		close(ch)
		return ch
	}
	if e.task.Status.IsTerminal() {
		ch <- t.eventLocked(e)
		close(ch)
		return ch
	}
	// Reject if too many subscribers already.
	if len(e.subscribers) >= maxSubscribers {
		close(ch)
		return ch
	}
	e.subscribers = append(e.subscribers, ch)
	return ch
}

// GetTask returns a copy of a task's current state.
func (t *ProgressTracker) GetTask(id string) (Task, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	e, ok := t.entries[id]
	if !ok {
		return Task{}, false
	}
	return e.task, true
}

// broadcast sends an event to all current subscribers without blocking.
func (t *ProgressTracker) broadcast(id string, event ProgressEvent) {
	t.mu.RLock()
	e, ok := t.entries[id]
	if !ok {
		t.mu.RUnlock()
		return
	}
	subs := make([]chan ProgressEvent, len(e.subscribers))
	copy(subs, e.subscribers)
	t.mu.RUnlock()

	for _, ch := range subs {
		select {
		case ch <- event:
		default:
		}
	}
}

// eventLocked builds a ProgressEvent from an entry. Caller must hold the lock.
func (t *ProgressTracker) eventLocked(e *trackerEntry) ProgressEvent {
	return ProgressEvent{
		TaskID:     e.task.ID,
		Downloaded: e.task.Downloaded,
		TotalSize:  e.task.TotalSize,
		Speed:      e.speed,
		ChunksDone: e.task.ChunksDone,
		Status:     e.task.Status,
	}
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
		switch e.task.Status {
		case StatusDownloading, StatusAssembling:
			s.Active++
			s.SpeedBPS += e.speed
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
		if e.task.Status.IsTerminal() && !e.task.CompletedAt.IsZero() && e.task.CompletedAt.Before(cutoff) {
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
		if e.task.Status.IsTerminal() {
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
