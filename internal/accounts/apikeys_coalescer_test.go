package accounts

import (
	"context"
	"testing"
	"time"
)

func TestAPIKeyCoalescerDeduplicatesAndHonorsCapacity(t *testing.T) {
	coalescer := NewAPIKeyLastSeenCoalescer(nil, APIKeyCoalescerConfig{
		Capacity: 3,
		Interval: time.Hour,
	})

	coalescer.Touch("key-1")
	coalescer.Touch("key-1")
	coalescer.Touch("key-2")
	coalescer.Touch("key-3")
	coalescer.Touch("key-4") // Should be dropped due to capacity 3

	coalescer.mu.Lock()
	count := len(coalescer.pending)
	_, hasKey4 := coalescer.pending["key-4"]
	coalescer.mu.Unlock()

	if count != 3 {
		t.Fatalf("pending count = %d, want 3", count)
	}
	if hasKey4 {
		t.Fatal("key-4 should have been dropped when capacity was exceeded")
	}

	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		coalescer.Start(ctx)
		close(stopped)
	}()
	cancel()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("coalescer Start did not exit on context cancel")
	}
}
