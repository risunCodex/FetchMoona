package platform

import (
	"fmt"
	"sync"
	"time"

	"fetchmoona/internal/extract"
)

// Circuit breaker states.
const (
	stateClosed   = "closed"
	stateOpen     = "open"
	stateHalfOpen = "half-open"
)

// CircuitBreaker tracks failures for a single platform and prevents requests
// when the failure threshold is exceeded.
type CircuitBreaker struct {
	name        string
	maxFailures int
	cooldown    time.Duration

	mu          sync.Mutex
	failures    int
	state       string
	lastFailure time.Time
	nowFn       func() time.Time // injectable clock for testing
}

// NewCircuitBreaker creates a circuit breaker for the given platform.
func NewCircuitBreaker(name string, maxFailures int, cooldown time.Duration) *CircuitBreaker {
	if maxFailures <= 0 {
		maxFailures = 5
	}
	if cooldown <= 0 {
		cooldown = 30 * time.Second
	}
	return &CircuitBreaker{
		name:        name,
		maxFailures: maxFailures,
		cooldown:    cooldown,
		state:       stateClosed,
		nowFn:       time.Now,
	}
}

// Allow returns true if the request should proceed. In closed state, always
// allows. In open state, checks if cooldown has elapsed to transition to
// half-open. In half-open state, allows exactly one probe request.
func (cb *CircuitBreaker) Allow() bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	switch cb.state {
	case stateClosed:
		return true
	case stateOpen:
		if cb.now().Sub(cb.lastFailure) >= cb.cooldown {
			cb.state = stateHalfOpen
			return true
		}
		return false
	case stateHalfOpen:
		// Only one probe at a time; deny additional requests while probing.
		return false
	default:
		return true
	}
}

// RecordSuccess resets the failure count and closes the circuit.
func (cb *CircuitBreaker) RecordSuccess() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.failures = 0
	cb.state = stateClosed
}

// RecordFailure increments the failure counter. If the threshold is reached,
// the circuit opens.
func (cb *CircuitBreaker) RecordFailure() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.failures++
	cb.lastFailure = cb.now()
	if cb.failures >= cb.maxFailures {
		cb.state = stateOpen
	}
}

// State returns the current circuit state for diagnostics.
func (cb *CircuitBreaker) State() string {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.state
}

// Reset force-resets the circuit breaker to closed state.
func (cb *CircuitBreaker) Reset() {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.failures = 0
	cb.state = stateClosed
	cb.lastFailure = time.Time{}
}

func (cb *CircuitBreaker) now() time.Time {
	if cb.nowFn != nil {
		return cb.nowFn()
	}
	return time.Now()
}

// ErrCircuitOpen is returned when the circuit breaker is open for a platform.
type ErrCircuitOpen struct {
	Platform   string
	RetryAfter time.Duration
}

func (e *ErrCircuitOpen) Error() string {
	return fmt.Sprintf("circuit breaker open for %s, retry after %s", e.Platform, e.RetryAfter)
}

// Is supports errors.Is matching against other ErrCircuitOpen values.
func (e *ErrCircuitOpen) Is(target error) bool {
	_, ok := target.(*ErrCircuitOpen)
	return ok
}

// NewCircuitOpenError creates an AppError wrapping ErrCircuitOpen so it
// integrates with the existing error taxonomy.
func NewCircuitOpenError(platform string, retryAfter time.Duration) *extract.AppError {
	return extract.WrapCode(
		extract.KindUpstreamFailure,
		"circuit_breaker_open",
		fmt.Sprintf("circuit breaker open for %s, retry after %s", platform, retryAfter),
		true,
		&ErrCircuitOpen{Platform: platform, RetryAfter: retryAfter},
	)
}

// IsCircuitBreakerFailure returns true if the error represents a network or
// upstream failure that should count toward the circuit breaker threshold.
// Validation errors, auth errors, and content-not-found errors do NOT trip
// the breaker.
func IsCircuitBreakerFailure(err error) bool {
	if err == nil {
		return false
	}
	appErr := extract.AsAppError(err)
	if appErr == nil {
		// Non-AppError (raw network error, context deadline, etc.) counts.
		return true
	}
	switch appErr.Kind {
	case extract.KindUpstreamFailure, extract.KindTimeout, extract.KindRateLimited:
		return true
	default:
		return false
	}
}
