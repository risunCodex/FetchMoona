package storage

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestJobQueue_NewJobQueue_Defaults(t *testing.T) {
	q := NewJobQueue(JobQueueConfig{})
	if q.maxConcurrent != 10 {
		t.Fatalf("expected default maxConcurrent=10, got %d", q.maxConcurrent)
	}
	if q.maxWaiting != 50 {
		t.Fatalf("expected default maxWaiting=50, got %d", q.maxWaiting)
	}
	if q.maxWaitTime != 2*time.Minute {
		t.Fatalf("expected default maxWaitTime=2m, got %v", q.maxWaitTime)
	}
}

func TestJobQueue_NewJobQueue_CustomConfig(t *testing.T) {
	q := NewJobQueue(JobQueueConfig{
		MaxConcurrent: 5,
		MaxWaiting:    20,
		MaxWaitTime:   30 * time.Second,
	})
	if q.maxConcurrent != 5 {
		t.Fatalf("expected maxConcurrent=5, got %d", q.maxConcurrent)
	}
	if q.maxWaiting != 20 {
		t.Fatalf("expected maxWaiting=20, got %d", q.maxWaiting)
	}
	if q.maxWaitTime != 30*time.Second {
		t.Fatalf("expected maxWaitTime=30s, got %v", q.maxWaitTime)
	}
}

func TestJobQueue_Submit_FastPath(t *testing.T) {
	q := NewJobQueue(JobQueueConfig{MaxConcurrent: 2, MaxWaiting: 5, MaxWaitTime: time.Second})

	// First two submits should succeed immediately (fast path).
	if err := q.Submit(context.Background(), PriorityFree); err != nil {
		t.Fatalf("first submit failed: %v", err)
	}
	if err := q.Submit(context.Background(), PriorityFree); err != nil {
		t.Fatalf("second submit failed: %v", err)
	}
	if q.active != 2 {
		t.Fatalf("expected active=2, got %d", q.active)
	}
}

func TestJobQueue_Submit_BlocksThenSucceedsAfterRelease(t *testing.T) {
	q := NewJobQueue(JobQueueConfig{MaxConcurrent: 1, MaxWaiting: 5, MaxWaitTime: 5 * time.Second})

	// Fill the single slot.
	if err := q.Submit(context.Background(), PriorityFree); err != nil {
		t.Fatalf("initial submit failed: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- q.Submit(context.Background(), PriorityFree)
	}()

	// Give the goroutine time to enqueue.
	time.Sleep(20 * time.Millisecond)

	stats := q.Stats()
	if stats.Waiting != 1 {
		t.Fatalf("expected 1 waiter, got %d", stats.Waiting)
	}

	// Release the slot — the blocked submit should succeed.
	q.Release()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("blocked submit returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked submit did not complete after release")
	}
}

func TestJobQueue_Submit_WaitingQueueFull(t *testing.T) {
	q := NewJobQueue(JobQueueConfig{MaxConcurrent: 1, MaxWaiting: 2, MaxWaitTime: 5 * time.Second})

	// Fill the slot.
	_ = q.Submit(context.Background(), PriorityFree)

	// Fill the waiting queue.
	for i := 0; i < 2; i++ {
		go func() {
			_ = q.Submit(context.Background(), PriorityFree)
		}()
	}
	time.Sleep(20 * time.Millisecond)

	// Next submit should fail immediately.
	err := q.Submit(context.Background(), PriorityFree)
	if err == nil {
		t.Fatal("expected error when waiting queue is full")
	}
	if err.Error() != "too many waiting jobs" {
		t.Fatalf("unexpected error message: %v", err)
	}
}

func TestJobQueue_Submit_Timeout(t *testing.T) {
	q := NewJobQueue(JobQueueConfig{MaxConcurrent: 1, MaxWaiting: 5, MaxWaitTime: 50 * time.Millisecond})

	// Fill the slot.
	_ = q.Submit(context.Background(), PriorityFree)

	err := q.Submit(context.Background(), PriorityFree)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if err.Error() != "job queue wait timeout exceeded" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestJobQueue_Submit_ContextCancelled(t *testing.T) {
	q := NewJobQueue(JobQueueConfig{MaxConcurrent: 1, MaxWaiting: 5, MaxWaitTime: 5 * time.Second})

	// Fill the slot.
	_ = q.Submit(context.Background(), PriorityFree)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- q.Submit(ctx, PriorityFree)
	}()

	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected context cancelled error")
		}
		if err != context.Canceled {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("submit did not return after context cancellation")
	}
}

func TestJobQueue_PriorityOrdering(t *testing.T) {
	q := NewJobQueue(JobQueueConfig{MaxConcurrent: 1, MaxWaiting: 10, MaxWaitTime: 5 * time.Second})

	// Fill the slot.
	_ = q.Submit(context.Background(), PriorityFree)

	// Submit waiters with different priorities.
	order := make([]Priority, 0, 3)
	var mu sync.Mutex
	var wg sync.WaitGroup

	priorities := []Priority{PriorityFree, PriorityAdmin, PriorityPremium}
	for _, p := range priorities {
		wg.Add(1)
		go func(pri Priority) {
			defer wg.Done()
			if err := q.Submit(context.Background(), pri); err != nil {
				t.Errorf("submit with priority %d failed: %v", pri, err)
				return
			}
			mu.Lock()
			order = append(order, pri)
			mu.Unlock()
			q.Release()
		}(p)
	}

	// Let all waiters enqueue.
	time.Sleep(30 * time.Millisecond)

	// Release the initial slot — waiters should be woken in priority order.
	q.Release()
	wg.Wait()

	// Expected order: Admin(0), Premium(2), Free(3)
	expected := []Priority{PriorityAdmin, PriorityPremium, PriorityFree}
	if len(order) != len(expected) {
		t.Fatalf("expected %d completions, got %d", len(expected), len(order))
	}
	for i, p := range expected {
		if order[i] != p {
			t.Fatalf("position %d: expected priority %d, got %d (full order: %v)", i, p, order[i], order)
		}
	}
}

func TestJobQueue_FIFOWithinSamePriority(t *testing.T) {
	q := NewJobQueue(JobQueueConfig{MaxConcurrent: 1, MaxWaiting: 10, MaxWaitTime: 5 * time.Second})

	// Fill the slot.
	_ = q.Submit(context.Background(), PriorityFree)

	// Submit 3 waiters at the same priority, sequentially to guarantee seq order.
	order := make([]int, 0, 3)
	var mu sync.Mutex
	var wg sync.WaitGroup

	for i := 0; i < 3; i++ {
		wg.Add(1)
		idx := i
		go func() {
			defer wg.Done()
			if err := q.Submit(context.Background(), PriorityFree); err != nil {
				t.Errorf("submit %d failed: %v", idx, err)
				return
			}
			mu.Lock()
			order = append(order, idx)
			mu.Unlock()
			q.Release()
		}()
		// Small delay to ensure sequential seq assignment.
		time.Sleep(5 * time.Millisecond)
	}

	// Release the initial slot.
	q.Release()
	wg.Wait()

	// Should be FIFO: 0, 1, 2.
	for i := 0; i < 3; i++ {
		if order[i] != i {
			t.Fatalf("expected FIFO order [0,1,2], got %v", order)
		}
	}
}

func TestJobQueue_Release_WakesHighestPriority(t *testing.T) {
	q := NewJobQueue(JobQueueConfig{MaxConcurrent: 1, MaxWaiting: 10, MaxWaitTime: 5 * time.Second})

	// Fill the slot.
	_ = q.Submit(context.Background(), PriorityFree)

	// Enqueue a Free waiter first, then a VIP waiter.
	freeReady := make(chan struct{})
	vipReady := make(chan struct{})

	go func() {
		_ = q.Submit(context.Background(), PriorityFree)
		close(freeReady)
		q.Release()
	}()
	time.Sleep(10 * time.Millisecond)

	go func() {
		_ = q.Submit(context.Background(), PriorityVIP)
		close(vipReady)
		q.Release()
	}()
	time.Sleep(10 * time.Millisecond)

	// Release — VIP should wake first despite being enqueued second.
	q.Release()

	select {
	case <-vipReady:
		// VIP woke first — correct.
	case <-freeReady:
		t.Fatal("Free priority woke before VIP")
	case <-time.After(2 * time.Second):
		t.Fatal("no waiter woke up")
	}
}

func TestJobQueue_Stats(t *testing.T) {
	q := NewJobQueue(JobQueueConfig{MaxConcurrent: 2, MaxWaiting: 10, MaxWaitTime: 5 * time.Second})

	// Fill both slots.
	_ = q.Submit(context.Background(), PriorityAdmin)
	_ = q.Submit(context.Background(), PriorityFree)

	// Add waiters.
	go func() { _ = q.Submit(context.Background(), PriorityVIP) }()
	go func() { _ = q.Submit(context.Background(), PriorityPremium) }()
	go func() { _ = q.Submit(context.Background(), PriorityFree) }()
	time.Sleep(30 * time.Millisecond)

	stats := q.Stats()
	if stats.Active != 2 {
		t.Fatalf("expected Active=2, got %d", stats.Active)
	}
	if stats.Waiting != 3 {
		t.Fatalf("expected Waiting=3, got %d", stats.Waiting)
	}
	if stats.WaitingByPriority[PriorityVIP] != 1 {
		t.Fatalf("expected 1 VIP waiter, got %d", stats.WaitingByPriority[PriorityVIP])
	}
	if stats.WaitingByPriority[PriorityPremium] != 1 {
		t.Fatalf("expected 1 Premium waiter, got %d", stats.WaitingByPriority[PriorityPremium])
	}
	if stats.WaitingByPriority[PriorityFree] != 1 {
		t.Fatalf("expected 1 Free waiter, got %d", stats.WaitingByPriority[PriorityFree])
	}

	// Cleanup: release all.
	q.Release()
	q.Release()
	q.Release()
	time.Sleep(30 * time.Millisecond)
}

func TestJobQueue_ConcurrentSafety(t *testing.T) {
	q := NewJobQueue(JobQueueConfig{MaxConcurrent: 5, MaxWaiting: 100, MaxWaitTime: 5 * time.Second})

	const goroutines = 50
	var wg sync.WaitGroup
	var submitted atomic.Int64

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := q.Submit(context.Background(), Priority(i%4)); err != nil {
				return
			}
			submitted.Add(1)
			// Simulate work.
			time.Sleep(time.Millisecond)
			q.Release()
		}()
	}

	wg.Wait()

	if submitted.Load() != goroutines {
		t.Fatalf("expected all %d goroutines to complete, got %d", goroutines, submitted.Load())
	}

	stats := q.Stats()
	if stats.Active != 0 {
		t.Fatalf("expected 0 active after all released, got %d", stats.Active)
	}
	if stats.Waiting != 0 {
		t.Fatalf("expected 0 waiting after all released, got %d", stats.Waiting)
	}
}
