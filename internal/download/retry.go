package download

import (
	"context"
	"math/rand"
	"time"
)

// RetryStrategy configures exponential backoff for retryable operations.
type RetryStrategy struct {
	MaxRetries    int
	InitialDelay  time.Duration
	MaxDelay      time.Duration
	BackoffFactor float64
}

// addJitter adds random jitter up to 25% of the base delay to prevent
// thundering herd when multiple clients retry simultaneously.
func addJitter(delay time.Duration) time.Duration {
	maxJitter := int64(delay / 4)
	if maxJitter <= 0 {
		return delay
	}
	jitter := time.Duration(rand.Int63n(maxJitter))
	return delay + jitter
}

// DefaultStrategy returns the default retry policy: 5 retries, 500ms initial,
// 30s max, doubling each attempt.
func DefaultStrategy() RetryStrategy {
	return RetryStrategy{
		MaxRetries:    5,
		InitialDelay:  500 * time.Millisecond,
		MaxDelay:      30 * time.Second,
		BackoffFactor: 2.0,
	}
}

// delayFor returns the backoff delay for a given attempt (0-indexed).
func (s RetryStrategy) delayFor(attempt int) time.Duration {
	d := float64(s.InitialDelay)
	for i := 0; i < attempt; i++ {
		d *= s.BackoffFactor
		if time.Duration(d) >= s.MaxDelay {
			return s.MaxDelay
		}
	}
	delay := time.Duration(d)
	if delay > s.MaxDelay {
		return s.MaxDelay
	}
	return addJitter(delay)
}

// WithRetries runs fn with exponential backoff until it succeeds, the context
// is cancelled, the error is deemed non-retryable, or retries are exhausted.
func WithRetries[T any](ctx context.Context, strategy RetryStrategy, fn func() (T, error), isRetryable func(error) bool) (T, error) {
	var zero T
	var lastErr error

	for attempt := 0; attempt <= strategy.MaxRetries; attempt++ {
		if attempt > 0 {
			delay := strategy.delayFor(attempt - 1)
			select {
			case <-ctx.Done():
				return zero, ctx.Err()
			case <-time.After(delay):
			}
		}

		result, err := fn()
		if err == nil {
			return result, nil
		}
		lastErr = err

		if isRetryable != nil && !isRetryable(err) {
			return zero, err
		}
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
	}

	return zero, lastErr
}
