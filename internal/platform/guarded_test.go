package platform

import (
	"context"
	"testing"
	"time"

	"fetchmoona/internal/extract"
)

func TestGuardedExtractor_PassesThroughWhenClosed(t *testing.T) {
	reg := NewBreakerRegistry(5, 30*time.Second)
	expected := &extract.Result{Platform: "youtube", Title: "Test Video"}
	inner := &fakeExtractor{result: expected}
	guarded := NewGuardedExtractor(inner, reg, "youtube")

	result, err := guarded.Extract(context.Background(), "https://youtube.com/watch?v=abc", extract.ExtractOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != expected {
		t.Fatalf("expected result to pass through, got %+v", result)
	}
}

func TestGuardedExtractor_ReturnsCircuitOpenError(t *testing.T) {
	reg := NewBreakerRegistry(2, 10*time.Second)
	inner := &fakeExtractor{result: &extract.Result{Platform: "twitter"}}
	guarded := NewGuardedExtractor(inner, reg, "twitter")

	// Trip the breaker manually.
	reg.Get("twitter").RecordFailure()
	reg.Get("twitter").RecordFailure()

	_, err := guarded.Extract(context.Background(), "https://twitter.com/post/123", extract.ExtractOptions{})
	if err == nil {
		t.Fatal("expected error when circuit is open")
	}

	appErr := extract.AsAppError(err)
	if appErr == nil {
		t.Fatalf("expected AppError, got %T: %v", err, err)
	}
	if appErr.Code != "circuit_breaker_open" {
		t.Fatalf("expected code circuit_breaker_open, got %s", appErr.Code)
	}
	if appErr.Kind != extract.KindUpstreamFailure {
		t.Fatalf("expected kind upstream_failure, got %s", appErr.Kind)
	}
}

func TestGuardedExtractor_RecordsSuccessOnExtract(t *testing.T) {
	reg := NewBreakerRegistry(3, 10*time.Second)
	inner := &fakeExtractor{result: &extract.Result{Platform: "tiktok"}}
	guarded := NewGuardedExtractor(inner, reg, "tiktok")

	// Record one failure first so we can verify success resets it.
	reg.Get("tiktok").RecordFailure()

	_, err := guarded.Extract(context.Background(), "https://tiktok.com/@user/video/123", extract.ExtractOptions{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	cb := reg.Get("tiktok")
	if cb.State() != stateClosed {
		t.Fatalf("expected closed state after success, got %s", cb.State())
	}
	cb.mu.Lock()
	failures := cb.failures
	cb.mu.Unlock()
	if failures != 0 {
		t.Fatalf("expected failures reset to 0 after success, got %d", failures)
	}
}

func TestGuardedExtractor_RecordsFailureOnUpstreamError(t *testing.T) {
	reg := NewBreakerRegistry(5, 10*time.Second)
	inner := &fakeExtractor{err: extract.Wrap(extract.KindUpstreamFailure, "503 from upstream", nil)}
	guarded := NewGuardedExtractor(inner, reg, "instagram")

	_, err := guarded.Extract(context.Background(), "https://instagram.com/p/abc", extract.ExtractOptions{})
	if err == nil {
		t.Fatal("expected error")
	}

	cb := reg.Get("instagram")
	cb.mu.Lock()
	failures := cb.failures
	cb.mu.Unlock()
	if failures != 1 {
		t.Fatalf("expected 1 failure recorded, got %d", failures)
	}

	// Also test timeout errors.
	inner.err = extract.Wrap(extract.KindTimeout, "context deadline exceeded", nil)
	_, _ = guarded.Extract(context.Background(), "https://instagram.com/p/abc", extract.ExtractOptions{})

	cb.mu.Lock()
	failures = cb.failures
	cb.mu.Unlock()
	if failures != 2 {
		t.Fatalf("expected 2 failures after timeout error, got %d", failures)
	}
}

func TestGuardedExtractor_DoesNotRecordFailureOnValidationError(t *testing.T) {
	reg := NewBreakerRegistry(3, 10*time.Second)

	tests := []struct {
		name string
		err  error
	}{
		{"invalid_input", extract.Wrap(extract.KindInvalidInput, "bad url", nil)},
		{"auth_required", extract.Wrap(extract.KindAuthRequired, "login needed", nil)},
		{"extraction_failed", extract.Wrap(extract.KindExtractionFailed, "no media found", nil)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inner := &fakeExtractor{err: tt.err}
			guarded := NewGuardedExtractor(inner, reg, tt.name)

			// Call multiple times — breaker should never trip.
			for i := 0; i < 5; i++ {
				_, _ = guarded.Extract(context.Background(), "https://example.com", extract.ExtractOptions{})
			}

			cb := reg.Get(tt.name)
			if cb.State() != stateClosed {
				t.Fatalf("expected breaker to stay closed for %s errors, got %s", tt.name, cb.State())
			}
			cb.mu.Lock()
			failures := cb.failures
			cb.mu.Unlock()
			if failures != 0 {
				t.Fatalf("expected 0 failures for %s errors, got %d", tt.name, failures)
			}
		})
	}
}

func TestGuardedExtractor_Integration_TripAndRecover(t *testing.T) {
	const maxFailures = 3
	const cooldown = 100 * time.Millisecond

	reg := NewBreakerRegistry(maxFailures, cooldown)
	inner := &fakeExtractor{err: extract.Wrap(extract.KindUpstreamFailure, "fail", nil)}
	guarded := NewGuardedExtractor(inner, reg, "integration")

	cb := reg.Get("integration")
	now := time.Now()
	cb.nowFn = func() time.Time { return now }

	// Phase 1: Trip the breaker with N failures.
	for i := 0; i < maxFailures; i++ {
		_, err := guarded.Extract(context.Background(), "https://example.com", extract.ExtractOptions{})
		if err == nil {
			t.Fatalf("expected error on failure %d", i+1)
		}
	}

	if cb.State() != stateOpen {
		t.Fatalf("expected breaker to be open after %d failures, got %s", maxFailures, cb.State())
	}

	// Phase 2: Verify requests are blocked while open.
	_, err := guarded.Extract(context.Background(), "https://example.com", extract.ExtractOptions{})
	if err == nil {
		t.Fatal("expected circuit open error")
	}
	appErr := extract.AsAppError(err)
	if appErr == nil || appErr.Code != "circuit_breaker_open" {
		t.Fatalf("expected circuit_breaker_open, got %v", err)
	}

	// Phase 3: Advance time past cooldown — breaker should transition to half-open.
	now = now.Add(cooldown + 10*time.Millisecond)

	// The next call should be allowed (half-open probe).
	// Make the inner extractor succeed now.
	inner.err = nil
	inner.result = &extract.Result{Platform: "integration", Title: "recovered"}

	result, err := guarded.Extract(context.Background(), "https://example.com", extract.ExtractOptions{})
	if err != nil {
		t.Fatalf("expected half-open probe to succeed, got error: %v", err)
	}
	if result.Title != "recovered" {
		t.Fatalf("expected result title 'recovered', got %s", result.Title)
	}

	// Phase 4: After successful probe, breaker should be closed again.
	if cb.State() != stateClosed {
		t.Fatalf("expected breaker to close after successful probe, got %s", cb.State())
	}

	// Verify normal operation resumes.
	result, err = guarded.Extract(context.Background(), "https://example.com", extract.ExtractOptions{})
	if err != nil {
		t.Fatalf("expected normal operation after recovery, got error: %v", err)
	}
	if result.Platform != "integration" {
		t.Fatalf("expected platform 'integration', got %s", result.Platform)
	}
}

func TestGuardedExtractor_Match_DelegatesToInner(t *testing.T) {
	reg := NewBreakerRegistry(5, 30*time.Second)
	inner := &fakeExtractor{result: &extract.Result{}}
	guarded := NewGuardedExtractor(inner, reg, "test")

	if !guarded.Match("https://example.com") {
		t.Fatal("expected Match to delegate to inner extractor")
	}
}
