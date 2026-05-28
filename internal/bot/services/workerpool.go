package services

import (
	"context"
	"sync/atomic"
)

// BotWorkerPool limits concurrent bot downloads using a buffered channel semaphore.
type BotWorkerPool struct {
	sem     chan struct{}
	queued  atomic.Int64
	maxConc int
}

// NewBotWorkerPool creates a worker pool with the given concurrency limit.
// If maxConcurrent <= 0, it defaults to 5.
func NewBotWorkerPool(maxConcurrent int) *BotWorkerPool {
	if maxConcurrent <= 0 {
		maxConcurrent = 5
	}
	return &BotWorkerPool{
		sem:     make(chan struct{}, maxConcurrent),
		maxConc: maxConcurrent,
	}
}

// Acquire blocks until a slot is available or the context is cancelled.
// Returns nil on success, or the context error if cancelled/timed out.
func (p *BotWorkerPool) Acquire(ctx context.Context) error {
	p.queued.Add(1)
	defer p.queued.Add(-1)

	select {
	case p.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Release frees a slot in the pool. Must be called after a successful Acquire.
func (p *BotWorkerPool) Release() {
	<-p.sem
}

// ActiveCount returns the number of currently active (acquired) slots.
func (p *BotWorkerPool) ActiveCount() int {
	return len(p.sem)
}

// QueuedCount returns the number of goroutines currently waiting to acquire a slot.
func (p *BotWorkerPool) QueuedCount() int {
	return int(p.queued.Load())
}

// MaxConcurrent returns the configured concurrency limit.
func (p *BotWorkerPool) MaxConcurrent() int {
	return p.maxConc
}
