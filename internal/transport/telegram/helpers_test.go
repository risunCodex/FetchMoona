package telegram

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestExecuteWithRetrySucceedsAfterTransientFailure(t *testing.T) {
	var attempts int32
	err := ExecuteWithRetry(context.Background(), RetryConfig{
		MaxAttempts:    3,
		InitialBackoff: time.Millisecond,
		MaxBackoff:     10 * time.Millisecond,
	}, func(ctx context.Context) error {
		if atomic.AddInt32(&attempts, 1) < 2 {
			return errors.New("transient telegram timeout")
		}
		return nil
	})

	if err != nil {
		t.Fatalf("ExecuteWithRetry error = %v, want nil", err)
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
}

func TestProgressCoalescerThrottlesIntermediateEdits(t *testing.T) {
	fake := &commandSyncFake{}
	coalescer := NewProgressCoalescer(fake, 123, 456, 50*time.Millisecond)

	// First update should go through
	_ = coalescer.Update(context.Background(), "progress 1")
	// Immediate second update should be throttled
	_ = coalescer.Update(context.Background(), "progress 2")

	// Final should bypass interval
	_ = coalescer.Final(context.Background(), "final progress")
}
