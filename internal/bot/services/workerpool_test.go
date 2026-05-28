package services

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewBotWorkerPool(t *testing.T) {
	t.Run("default concurrency for zero", func(t *testing.T) {
		pool := NewBotWorkerPool(0)
		if pool.MaxConcurrent() != 5 {
			t.Errorf("expected default max 5, got %d", pool.MaxConcurrent())
		}
	})

	t.Run("default concurrency for negative", func(t *testing.T) {
		pool := NewBotWorkerPool(-3)
		if pool.MaxConcurrent() != 5 {
			t.Errorf("expected default max 5, got %d", pool.MaxConcurrent())
		}
	})

	t.Run("custom concurrency", func(t *testing.T) {
		pool := NewBotWorkerPool(10)
		if pool.MaxConcurrent() != 10 {
			t.Errorf("expected max 10, got %d", pool.MaxConcurrent())
		}
	})
}

func TestBotWorkerPool_Acquire(t *testing.T) {
	t.Run("succeeds immediately when slots available", func(t *testing.T) {
		pool := NewBotWorkerPool(3)
		ctx := context.Background()

		err := pool.Acquire(ctx)
		if err != nil {
			t.Fatalf("expected nil error, got %v", err)
		}
		defer pool.Release()

		if pool.ActiveCount() != 1 {
			t.Errorf("expected active count 1, got %d", pool.ActiveCount())
		}
	})

	t.Run("blocks when all slots taken then succeeds after release", func(t *testing.T) {
		pool := NewBotWorkerPool(1)
		ctx := context.Background()

		// Fill the single slot.
		err := pool.Acquire(ctx)
		if err != nil {
			t.Fatalf("first acquire failed: %v", err)
		}

		acquired := make(chan struct{})
		go func() {
			if err := pool.Acquire(ctx); err != nil {
				t.Errorf("second acquire failed: %v", err)
			}
			close(acquired)
		}()

		// Give the goroutine time to block.
		time.Sleep(50 * time.Millisecond)

		select {
		case <-acquired:
			t.Fatal("second acquire should not have succeeded yet")
		default:
		}

		// Release the slot so the blocked goroutine can proceed.
		pool.Release()

		select {
		case <-acquired:
			// success
		case <-time.After(2 * time.Second):
			t.Fatal("second acquire did not succeed after release")
		}

		pool.Release() // release the second acquire
	})

	t.Run("returns context error when cancelled while waiting", func(t *testing.T) {
		pool := NewBotWorkerPool(1)
		ctx := context.Background()

		// Fill the slot.
		err := pool.Acquire(ctx)
		if err != nil {
			t.Fatalf("first acquire failed: %v", err)
		}
		defer pool.Release()

		cancelCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()

		err = pool.Acquire(cancelCtx)
		if err == nil {
			t.Fatal("expected error from cancelled context, got nil")
			pool.Release()
		}
		if err != context.DeadlineExceeded {
			t.Errorf("expected DeadlineExceeded, got %v", err)
		}
	})
}

func TestBotWorkerPool_ActiveCount(t *testing.T) {
	pool := NewBotWorkerPool(5)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if err := pool.Acquire(ctx); err != nil {
			t.Fatalf("acquire %d failed: %v", i, err)
		}
	}

	if pool.ActiveCount() != 3 {
		t.Errorf("expected active count 3, got %d", pool.ActiveCount())
	}

	pool.Release()
	if pool.ActiveCount() != 2 {
		t.Errorf("expected active count 2 after release, got %d", pool.ActiveCount())
	}

	pool.Release()
	pool.Release()
	if pool.ActiveCount() != 0 {
		t.Errorf("expected active count 0 after all releases, got %d", pool.ActiveCount())
	}
}

func TestBotWorkerPool_ConcurrentSafety(t *testing.T) {
	pool := NewBotWorkerPool(5)
	ctx := context.Background()

	const goroutines = 50
	const iterations = 20

	var wg sync.WaitGroup
	var maxSeen atomic.Int64

	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				if err := pool.Acquire(ctx); err != nil {
					t.Errorf("acquire failed: %v", err)
					return
				}

				current := int64(pool.ActiveCount())
				for {
					old := maxSeen.Load()
					if current <= old || maxSeen.CompareAndSwap(old, current) {
						break
					}
				}

				// Simulate brief work.
				time.Sleep(time.Millisecond)
				pool.Release()
			}
		}()
	}

	wg.Wait()

	if maxSeen.Load() > 5 {
		t.Errorf("concurrency exceeded pool limit: max seen %d, limit 5", maxSeen.Load())
	}

	if pool.ActiveCount() != 0 {
		t.Errorf("expected 0 active after all done, got %d", pool.ActiveCount())
	}
}
