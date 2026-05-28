package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"fetchmoona/internal/extract"
)

func TestRetryWithBackoff_SucceedsFirstAttempt(t *testing.T) {
	cfg := RetryConfig{
		MaxAttempts: 3,
		BaseDelay:   10 * time.Millisecond,
		MaxDelay:    50 * time.Millisecond,
	}

	calls := 0
	err := RetryWithBackoff(context.Background(), cfg, func() error {
		calls++
		return nil
	})

	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if calls != 1 {
		t.Errorf("expected 1 call, got %d", calls)
	}
}

func TestRetryWithBackoff_RetriesAndSucceeds(t *testing.T) {
	cfg := RetryConfig{
		MaxAttempts: 3,
		BaseDelay:   10 * time.Millisecond,
		MaxDelay:    50 * time.Millisecond,
	}

	calls := 0
	err := RetryWithBackoff(context.Background(), cfg, func() error {
		calls++
		if calls < 2 {
			return fmt.Errorf("connection refused")
		}
		return nil
	})

	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if calls != 2 {
		t.Errorf("expected 2 calls, got %d", calls)
	}
}

func TestRetryWithBackoff_ExhaustsAllAttempts(t *testing.T) {
	cfg := RetryConfig{
		MaxAttempts: 3,
		BaseDelay:   10 * time.Millisecond,
		MaxDelay:    50 * time.Millisecond,
	}

	calls := 0
	transientErr := fmt.Errorf("connection reset")
	err := RetryWithBackoff(context.Background(), cfg, func() error {
		calls++
		return transientErr
	})

	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if err.Error() != transientErr.Error() {
		t.Errorf("expected last error %q, got %q", transientErr, err)
	}
	if calls != 3 {
		t.Errorf("expected 3 calls, got %d", calls)
	}
}

func TestRetryWithBackoff_RespectsContextCancellation(t *testing.T) {
	cfg := RetryConfig{
		MaxAttempts: 10,
		BaseDelay:   50 * time.Millisecond,
		MaxDelay:    200 * time.Millisecond,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()

	calls := 0
	err := RetryWithBackoff(ctx, cfg, func() error {
		calls++
		return fmt.Errorf("connection refused")
	})

	if err == nil {
		t.Fatal("expected error, got nil")
	}
	// Should not have completed all 10 attempts due to context cancellation.
	if calls >= 10 {
		t.Errorf("expected fewer than 10 calls due to context cancellation, got %d", calls)
	}
}

func TestRetryWithBackoff_OnRetryCallback(t *testing.T) {
	var attempts []int
	cfg := RetryConfig{
		MaxAttempts: 4,
		BaseDelay:   10 * time.Millisecond,
		MaxDelay:    50 * time.Millisecond,
		OnRetry: func(attempt int) {
			attempts = append(attempts, attempt)
		},
	}

	calls := 0
	_ = RetryWithBackoff(context.Background(), cfg, func() error {
		calls++
		if calls < 4 {
			return fmt.Errorf("i/o timeout")
		}
		return nil
	})

	// OnRetry is called with attempt+1 before each retry (not the first attempt).
	// With 4 calls total (first fails, second fails, third fails, fourth succeeds),
	// OnRetry should be called for attempts 2, 3, 4.
	expected := []int{2, 3, 4}
	if len(attempts) != len(expected) {
		t.Fatalf("expected %d OnRetry calls, got %d: %v", len(expected), len(attempts), attempts)
	}
	for i, v := range expected {
		if attempts[i] != v {
			t.Errorf("OnRetry call %d: expected attempt %d, got %d", i, v, attempts[i])
		}
	}
}

func TestRetryWithBackoff_StopsOnNonRetryableError(t *testing.T) {
	cfg := RetryConfig{
		MaxAttempts: 5,
		BaseDelay:   10 * time.Millisecond,
		MaxDelay:    50 * time.Millisecond,
	}

	nonRetryable := &extract.AppError{
		Kind:      "invalid_input",
		Code:      "validation_failed",
		Message:   "bad request",
		Retryable: false,
	}

	calls := 0
	err := RetryWithBackoff(context.Background(), cfg, func() error {
		calls++
		return nonRetryable
	})

	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if calls != 1 {
		t.Errorf("expected 1 call (no retry for non-retryable), got %d", calls)
	}
}

func TestRetryWithBackoff_DefaultConfig(t *testing.T) {
	// Zero-value config should use defaults.
	cfg := RetryConfig{}

	calls := 0
	err := RetryWithBackoff(context.Background(), cfg, func() error {
		calls++
		return nil
	})

	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if calls != 1 {
		t.Errorf("expected 1 call, got %d", calls)
	}
}

func TestRetryWithBackoff_ConcurrentSafety(t *testing.T) {
	cfg := RetryConfig{
		MaxAttempts: 3,
		BaseDelay:   5 * time.Millisecond,
		MaxDelay:    20 * time.Millisecond,
	}

	var completed atomic.Int64
	const goroutines = 20

	done := make(chan struct{})
	for i := 0; i < goroutines; i++ {
		go func() {
			calls := 0
			_ = RetryWithBackoff(context.Background(), cfg, func() error {
				calls++
				if calls < 2 {
					return fmt.Errorf("connection refused")
				}
				return nil
			})
			completed.Add(1)
			if completed.Load() == int64(goroutines) {
				close(done)
			}
		}()
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for concurrent retries")
	}
}

// --- IsRetryable tests ---

func TestIsRetryable_NilError(t *testing.T) {
	if IsRetryable(nil) {
		t.Error("expected false for nil error")
	}
}

func TestIsRetryable_NetworkErrors(t *testing.T) {
	t.Run("net.OpError", func(t *testing.T) {
		err := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
		if !IsRetryable(err) {
			t.Error("expected net.OpError to be retryable")
		}
	})

	t.Run("net.DNSError", func(t *testing.T) {
		err := &net.DNSError{Err: "no such host", Name: "example.com"}
		if !IsRetryable(err) {
			t.Error("expected net.DNSError to be retryable")
		}
	})

	t.Run("timeout error via net.Error interface", func(t *testing.T) {
		err := &timeoutError{}
		if !IsRetryable(err) {
			t.Error("expected timeout net.Error to be retryable")
		}
	})
}

func TestIsRetryable_TransientPatterns(t *testing.T) {
	patterns := []string{
		"connection refused",
		"connection reset by peer",
		"connection timed out",
		"i/o timeout",
		"unexpected eof",
		"server misbehaving",
		"temporary failure in name resolution",
		"service unavailable",
		"bad gateway",
		"gateway timeout",
		"upstream request failed",
		"got status 500 from server",
		"got status 502 from server",
		"got status 503 from server",
		"got status 504 from server",
	}

	for _, p := range patterns {
		t.Run(p, func(t *testing.T) {
			err := fmt.Errorf("request failed: %s", p)
			if !IsRetryable(err) {
				t.Errorf("expected error containing %q to be retryable", p)
			}
		})
	}
}

func TestIsRetryable_AppErrorRetryable(t *testing.T) {
	err := &extract.AppError{
		Kind:      "upstream_failure",
		Code:      "upstream_error",
		Message:   "upstream failed",
		Retryable: true,
	}
	if !IsRetryable(err) {
		t.Error("expected AppError with Retryable=true to be retryable")
	}
}

func TestIsRetryable_NonRetryableErrors(t *testing.T) {
	t.Run("AppError with Retryable=false", func(t *testing.T) {
		err := &extract.AppError{
			Kind:      "invalid_input",
			Code:      "validation_failed",
			Message:   "invalid URL",
			Retryable: false,
		}
		if IsRetryable(err) {
			t.Error("expected AppError with Retryable=false to not be retryable")
		}
	})

	t.Run("context.Canceled", func(t *testing.T) {
		if IsRetryable(context.Canceled) {
			t.Error("expected context.Canceled to not be retryable")
		}
	})

	t.Run("plain non-matching error", func(t *testing.T) {
		err := errors.New("file not found")
		if IsRetryable(err) {
			t.Error("expected plain non-matching error to not be retryable")
		}
	})

	t.Run("validation error string", func(t *testing.T) {
		err := errors.New("invalid input: missing required field")
		if IsRetryable(err) {
			t.Error("expected validation error to not be retryable")
		}
	})
}

// timeoutError implements net.Error for testing.
type timeoutError struct{}

func (e *timeoutError) Error() string   { return "i/o timeout" }
func (e *timeoutError) Timeout() bool   { return true }
func (e *timeoutError) Temporary() bool { return true }
