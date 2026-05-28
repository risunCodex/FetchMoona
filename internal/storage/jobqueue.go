package storage

import (
	"container/heap"
	"context"
	"fmt"
	"sync"
	"time"
)

// Priority represents job priority level. Lower value = higher priority.
type Priority int

const (
	PriorityAdmin   Priority = 0
	PriorityVIP     Priority = 1
	PriorityPremium Priority = 2
	PriorityFree    Priority = 3
)

// QueueStats holds current queue statistics.
type QueueStats struct {
	Active            int
	Waiting           int
	WaitingByPriority [4]int
}

// waiter represents a goroutine waiting for a concurrency slot.
type waiter struct {
	priority  Priority
	seq       uint64 // insertion order for FIFO within same priority
	ready     chan struct{}
	cancelled bool
}

// waiterHeap implements heap.Interface for priority-ordered waiters.
type waiterHeap []*waiter

func (h waiterHeap) Len() int { return len(h) }

func (h waiterHeap) Less(i, j int) bool {
	if h[i].priority != h[j].priority {
		return h[i].priority < h[j].priority
	}
	return h[i].seq < h[j].seq
}

func (h waiterHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }

func (h *waiterHeap) Push(x any) {
	*h = append(*h, x.(*waiter))
}

func (h *waiterHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	old[n-1] = nil
	*h = old[:n-1]
	return item
}

// JobQueue manages concurrency slots with priority-based waiting.
type JobQueue struct {
	maxConcurrent int
	maxWaiting    int
	maxWaitTime   time.Duration

	mu      sync.Mutex
	active  int
	seq     uint64
	waiters waiterHeap
}

// JobQueueConfig holds configuration for creating a JobQueue.
type JobQueueConfig struct {
	MaxConcurrent int
	MaxWaiting    int
	MaxWaitTime   time.Duration
}

// NewJobQueue creates a new priority-based job queue.
func NewJobQueue(cfg JobQueueConfig) *JobQueue {
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 10
	}
	if cfg.MaxWaiting <= 0 {
		cfg.MaxWaiting = 50
	}
	if cfg.MaxWaitTime <= 0 {
		cfg.MaxWaitTime = 2 * time.Minute
	}
	q := &JobQueue{
		maxConcurrent: cfg.MaxConcurrent,
		maxWaiting:    cfg.MaxWaiting,
		maxWaitTime:   cfg.MaxWaitTime,
	}
	heap.Init(&q.waiters)
	return q
}

// Submit waits for a concurrency slot, respecting priority order.
// Returns nil when a slot is acquired, or an error if the queue is full,
// the wait times out, or the context is cancelled.
func (q *JobQueue) Submit(ctx context.Context, priority Priority) error {
	q.mu.Lock()

	// Fast path: slot available immediately.
	if q.active < q.maxConcurrent {
		q.active++
		q.mu.Unlock()
		return nil
	}

	// Check if waiting queue is full.
	if q.waiters.Len() >= q.maxWaiting {
		q.mu.Unlock()
		return fmt.Errorf("too many waiting jobs")
	}

	// Enqueue this waiter.
	q.seq++
	w := &waiter{
		priority: priority,
		seq:      q.seq,
		ready:    make(chan struct{}, 1),
	}
	heap.Push(&q.waiters, w)
	q.mu.Unlock()

	// Wait for slot, timeout, or context cancellation.
	timer := time.NewTimer(q.maxWaitTime)
	defer timer.Stop()

	select {
	case <-w.ready:
		return nil
	case <-ctx.Done():
		q.removeWaiter(w)
		return ctx.Err()
	case <-timer.C:
		q.removeWaiter(w)
		return fmt.Errorf("job queue wait timeout exceeded")
	}
}

// Release signals that a concurrency slot is free. The highest-priority
// waiter (lowest Priority value, FIFO within same level) is woken next.
func (q *JobQueue) Release() {
	q.mu.Lock()
	defer q.mu.Unlock()

	// Try to hand the slot to the next waiter.
	for q.waiters.Len() > 0 {
		w := heap.Pop(&q.waiters).(*waiter)
		if w.cancelled {
			continue
		}
		// Hand slot directly to this waiter (don't decrement active).
		w.ready <- struct{}{}
		return
	}

	// No waiters — release the slot.
	if q.active > 0 {
		q.active--
	}
}

// Stats returns current queue statistics.
func (q *JobQueue) Stats() QueueStats {
	q.mu.Lock()
	defer q.mu.Unlock()

	stats := QueueStats{
		Active:  q.active,
		Waiting: 0,
	}
	for _, w := range q.waiters {
		if !w.cancelled {
			stats.Waiting++
			if int(w.priority) < len(stats.WaitingByPriority) {
				stats.WaitingByPriority[w.priority]++
			}
		}
	}
	return stats
}

// removeWaiter marks a waiter as cancelled so Release skips it.
func (q *JobQueue) removeWaiter(w *waiter) {
	q.mu.Lock()
	defer q.mu.Unlock()

	// If the waiter was already signaled between our select and this call,
	// we acquired the slot — release it back.
	select {
	case <-w.ready:
		// We got the slot after all; release it for the next waiter.
		q.releaseSlotLocked()
		return
	default:
	}

	w.cancelled = true
}

// releaseSlotLocked hands a slot to the next non-cancelled waiter or decrements active.
// Must be called with q.mu held.
func (q *JobQueue) releaseSlotLocked() {
	for q.waiters.Len() > 0 {
		w := heap.Pop(&q.waiters).(*waiter)
		if w.cancelled {
			continue
		}
		w.ready <- struct{}{}
		return
	}
	if q.active > 0 {
		q.active--
	}
}
