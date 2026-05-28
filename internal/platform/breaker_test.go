package platform

import (
	"context"
	"errors"
	"testing"
	"time"

	"fetchmoona/internal/extract"
)

func TestCircuitBreaker_ClosedAllowsRequests(t *testing.T) {
	cb := NewCircuitBreaker("test", 3, 10*time.Second)
	if !cb.Allow() {
		t.Fatal("expected closed breaker to allow requests")
	}
	if cb.State() != stateClosed {
		t.Fatalf("expected state closed, got %s", cb.State())
	}
}

func TestCircuitBreaker_OpensAfterMaxFailures(t *testing.T) {
	cb := NewCircuitBreaker("test", 3, 10*time.Second)
	cb.RecordFailure()
	cb.RecordFailure()
	if cb.State() != stateClosed {
		t.Fatalf("expected state closed after 2 failures, got %s", cb.State())
	}
	cb.RecordFailure()
	if cb.State() != stateOpen {
		t.Fatalf("expected state open after 3 failures, got %s", cb.State())
	}
	if cb.Allow() {
		t.Fatal("expected open breaker to deny requests")
	}
}

func TestCircuitBreaker_HalfOpenAfterCooldown(t *testing.T) {
	cb := NewCircuitBreaker("test", 2, 100*time.Millisecond)
	now := time.Now()
	cb.nowFn = func() time.Time { return now }

	cb.RecordFailure()
	cb.RecordFailure()
	if cb.State() != stateOpen {
		t.Fatalf("expected open, got %s", cb.State())
	}

	// Advance time past cooldown.
	now = now.Add(150 * time.Millisecond)
	if !cb.Allow() {
		t.Fatal("expected half-open breaker to allow one probe")
	}
	if cb.State() != stateHalfOpen {
		t.Fatalf("expected half-open, got %s", cb.State())
	}

	// Second request in half-open should be denied.
	if cb.Allow() {
		t.Fatal("expected half-open breaker to deny second request")
	}
}

func TestCircuitBreaker_SuccessClosesFromHalfOpen(t *testing.T) {
	cb := NewCircuitBreaker("test", 2, 100*time.Millisecond)
	now := time.Now()
	cb.nowFn = func() time.Time { return now }

	cb.RecordFailure()
	cb.RecordFailure()
	now = now.Add(150 * time.Millisecond)
	cb.Allow() // transitions to half-open

	cb.RecordSuccess()
	if cb.State() != stateClosed {
		t.Fatalf("expected closed after success, got %s", cb.State())
	}
	if !cb.Allow() {
		t.Fatal("expected closed breaker to allow requests")
	}
}

func TestCircuitBreaker_FailureInHalfOpenReopens(t *testing.T) {
	cb := NewCircuitBreaker("test", 2, 100*time.Millisecond)
	now := time.Now()
	cb.nowFn = func() time.Time { return now }

	cb.RecordFailure()
	cb.RecordFailure()
	now = now.Add(150 * time.Millisecond)
	cb.Allow() // transitions to half-open

	cb.RecordFailure()
	if cb.State() != stateOpen {
		t.Fatalf("expected open after half-open failure, got %s", cb.State())
	}
}

func TestCircuitBreaker_Reset(t *testing.T) {
	cb := NewCircuitBreaker("test", 2, 10*time.Second)
	cb.RecordFailure()
	cb.RecordFailure()
	if cb.State() != stateOpen {
		t.Fatalf("expected open, got %s", cb.State())
	}
	cb.Reset()
	if cb.State() != stateClosed {
		t.Fatalf("expected closed after reset, got %s", cb.State())
	}
	if !cb.Allow() {
		t.Fatal("expected allow after reset")
	}
}

func TestBreakerRegistry_GetOrCreate(t *testing.T) {
	reg := NewBreakerRegistry(5, 30*time.Second)
	cb1 := reg.Get("twitter")
	cb2 := reg.Get("twitter")
	if cb1 != cb2 {
		t.Fatal("expected same breaker instance for same platform")
	}
	cb3 := reg.Get("tiktok")
	if cb1 == cb3 {
		t.Fatal("expected different breaker for different platform")
	}
}

func TestBreakerRegistry_Stats(t *testing.T) {
	reg := NewBreakerRegistry(2, 10*time.Second)
	reg.Get("twitter").RecordFailure()
	reg.Get("twitter").RecordFailure()
	reg.Get("tiktok") // just create, stays closed

	stats := reg.Stats()
	if stats["twitter"] != stateOpen {
		t.Fatalf("expected twitter open, got %s", stats["twitter"])
	}
	if stats["tiktok"] != stateClosed {
		t.Fatalf("expected tiktok closed, got %s", stats["tiktok"])
	}
}

func TestIsCircuitBreakerFailure(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		expect bool
	}{
		{"nil", nil, false},
		{"raw error", errors.New("connection refused"), true},
		{"upstream failure", extract.Wrap(extract.KindUpstreamFailure, "fail", nil), true},
		{"timeout", extract.Wrap(extract.KindTimeout, "timeout", nil), true},
		{"rate limited", extract.WrapCode(extract.KindRateLimited, "rl", "rate limited", true, nil), true},
		{"invalid input", extract.Wrap(extract.KindInvalidInput, "bad url", nil), false},
		{"auth required", extract.Wrap(extract.KindAuthRequired, "login", nil), false},
		{"extraction failed", extract.Wrap(extract.KindExtractionFailed, "no media", nil), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := IsCircuitBreakerFailure(tt.err)
			if got != tt.expect {
				t.Fatalf("IsCircuitBreakerFailure(%v) = %v, want %v", tt.err, got, tt.expect)
			}
		})
	}
}

func TestGuardedExtractor_BlocksWhenOpen(t *testing.T) {
	reg := NewBreakerRegistry(2, 10*time.Second)
	inner := &fakeExtractor{result: &extract.Result{Platform: "test"}}
	guarded := NewGuardedExtractor(inner, reg, "test")

	// Trip the breaker.
	reg.Get("test").RecordFailure()
	reg.Get("test").RecordFailure()

	_, err := guarded.Extract(context.Background(), "https://example.com", extract.ExtractOptions{})
	if err == nil {
		t.Fatal("expected error when circuit is open")
	}
	appErr := extract.AsAppError(err)
	if appErr == nil || appErr.Code != "circuit_breaker_open" {
		t.Fatalf("expected circuit_breaker_open error, got %v", err)
	}
}

func TestGuardedExtractor_RecordsSuccessAndFailure(t *testing.T) {
	reg := NewBreakerRegistry(3, 10*time.Second)
	inner := &fakeExtractor{result: &extract.Result{Platform: "test"}}
	guarded := NewGuardedExtractor(inner, reg, "test")

	// Successful extraction.
	_, err := guarded.Extract(context.Background(), "https://example.com", extract.ExtractOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if reg.Get("test").State() != stateClosed {
		t.Fatal("expected closed after success")
	}

	// Upstream failure.
	inner.err = extract.Wrap(extract.KindUpstreamFailure, "fail", nil)
	inner.result = nil
	_, err = guarded.Extract(context.Background(), "https://example.com", extract.ExtractOptions{})
	if err == nil {
		t.Fatal("expected error")
	}
	cb := reg.Get("test")
	cb.mu.Lock()
	failures := cb.failures
	cb.mu.Unlock()
	if failures != 1 {
		t.Fatalf("expected 1 failure recorded, got %d", failures)
	}
}

func TestGuardedExtractor_DoesNotCountValidationErrors(t *testing.T) {
	reg := NewBreakerRegistry(3, 10*time.Second)
	inner := &fakeExtractor{err: extract.Wrap(extract.KindExtractionFailed, "no media", nil)}
	guarded := NewGuardedExtractor(inner, reg, "test")

	_, _ = guarded.Extract(context.Background(), "https://example.com", extract.ExtractOptions{})
	_, _ = guarded.Extract(context.Background(), "https://example.com", extract.ExtractOptions{})
	_, _ = guarded.Extract(context.Background(), "https://example.com", extract.ExtractOptions{})

	if reg.Get("test").State() != stateClosed {
		t.Fatal("expected breaker to stay closed for non-network errors")
	}
}

type fakeExtractor struct {
	result *extract.Result
	err    error
}

func (f *fakeExtractor) Match(string) bool { return true }
func (f *fakeExtractor) Extract(_ context.Context, _ string, _ extract.ExtractOptions) (*extract.Result, error) {
	return f.result, f.err
}
