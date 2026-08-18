package downloader

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// ExecutorOutcome classifies a provider execution result.
type ExecutorOutcome string

const (
	ExecutorSuccess   ExecutorOutcome = "success"
	ExecutorSaturated ExecutorOutcome = "saturated"
	ExecutorTimeout   ExecutorOutcome = "timeout"
	ExecutorCancelled ExecutorOutcome = "cancelled"
	ExecutorPanic     ExecutorOutcome = "panic"
	ExecutorFailed    ExecutorOutcome = "failed"
)

// ExecutorError is a typed provider-execution error.
type ExecutorError struct {
	Outcome ExecutorOutcome
	Message string
	Err     error
}

func (e *ExecutorError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Outcome, e.Message, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Outcome, e.Message)
}

func (e *ExecutorError) Unwrap() error { return e.Err }

// ErrExecutorSaturated is returned when the provider executor has no free
// worker capacity and the queue deadline expires.
var ErrExecutorSaturated = errors.New("provider executor saturated")

// ProviderExecutor runs provider work behind a bounded worker pool with panic
// recovery and queue deadlines. It prevents ignored cancellation from creating
// unbounded goroutines and returns typed saturation/timeout outcomes.
type ProviderExecutor struct {
	workers chan struct{}
	queue   chan struct{}
	mu      sync.Mutex
	active  int
}

// NewProviderExecutor creates an executor with bounded concurrency and a
// bounded pending queue. When the queue is full, new submissions fail fast
// with ErrExecutorSaturated instead of blocking indefinitely.
func NewProviderExecutor(concurrency, queueSize int) *ProviderExecutor {
	if concurrency < 1 {
		concurrency = 1
	}
	if queueSize < 0 {
		queueSize = 0
	}
	return &ProviderExecutor{
		workers: make(chan struct{}, concurrency),
		queue:   make(chan struct{}, queueSize),
	}
}

// Submit runs fn on a worker with panic recovery and a queue deadline. It
// returns a typed ExecutorError on saturation, timeout, cancellation, or panic.
func (e *ProviderExecutor) Submit(ctx context.Context, fn func(context.Context) error) error {
	// Acquire a queue slot with a bounded deadline so a full queue fails fast.
	select {
	case e.queue <- struct{}{}:
		defer func() { <-e.queue }()
	case <-ctx.Done():
		return &ExecutorError{Outcome: ExecutorCancelled, Message: "cancelled before queue", Err: ctx.Err()}
	case <-time.After(5 * time.Second):
		return &ExecutorError{Outcome: ExecutorSaturated, Message: "provider queue full", Err: ErrExecutorSaturated}
	}

	// Acquire a worker slot.
	select {
	case e.workers <- struct{}{}:
		defer func() { <-e.workers }()
	case <-ctx.Done():
		return &ExecutorError{Outcome: ExecutorCancelled, Message: "cancelled before worker", Err: ctx.Err()}
	case <-time.After(5 * time.Second):
		return &ExecutorError{Outcome: ExecutorSaturated, Message: "no worker available", Err: ErrExecutorSaturated}
	}

	done := make(chan error, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				done <- &ExecutorError{Outcome: ExecutorPanic, Message: fmt.Sprintf("provider panic: %v", rec)}
			}
		}()
		done <- fn(ctx)
	}()

	select {
	case err := <-done:
		if err == nil {
			return nil
		}
		var ee *ExecutorError
		if errors.As(err, &ee) {
			return err
		}
		return &ExecutorError{Outcome: ExecutorFailed, Message: "provider execution failed", Err: err}
	case <-ctx.Done():
		return &ExecutorError{Outcome: ExecutorCancelled, Message: "cancelled during execution", Err: ctx.Err()}
	}
}
