package api

import (
	"errors"
	"sync"
	"time"
)

// CircuitState represents the state of a circuit breaker
type CircuitState int

const (
	CircuitClosed CircuitState = iota
	CircuitOpen
	CircuitHalfOpen
)

// CircuitBreaker implements the circuit breaker pattern to prevent cascade failures
type CircuitBreaker struct {
	mu                sync.RWMutex
	failures          map[string]*platformState
	failureThreshold  int           // Number of failures before opening circuit
	successThreshold  int           // Number of successes in half-open to close circuit
	timeout           time.Duration // Time to wait before trying half-open
}

type platformState struct {
	state         CircuitState
	failureCount  int
	successCount  int
	lastFailure   time.Time
	openedAt      time.Time
}

// NewCircuitBreaker creates a new circuit breaker with default configuration
func NewCircuitBreaker() *CircuitBreaker {
	return &CircuitBreaker{
		failures:         make(map[string]*platformState),
		failureThreshold: 5,              // Open circuit after 5 consecutive failures
		successThreshold: 2,              // Close circuit after 2 successes in half-open
		timeout:          30 * time.Second, // Wait 30s before trying half-open
	}
}

// ErrCircuitOpen is returned when the circuit is open and requests are blocked
var ErrCircuitOpen = errors.New("circuit breaker is open")

// Allow checks if a request to the platform should be allowed
func (cb *CircuitBreaker) Allow(platform string) error {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	state, exists := cb.failures[platform]
	if !exists {
		// First request to this platform, initialize as closed
		cb.failures[platform] = &platformState{
			state: CircuitClosed,
		}
		return nil
	}

	switch state.state {
	case CircuitClosed:
		// Circuit is closed, allow request
		return nil

	case CircuitOpen:
		// Check if timeout has elapsed
		if time.Since(state.openedAt) > cb.timeout {
			// Transition to half-open
			state.state = CircuitHalfOpen
			state.successCount = 0
			return nil
		}
		// Still in timeout period, block request
		return ErrCircuitOpen

	case CircuitHalfOpen:
		// Allow limited requests in half-open state
		return nil
	}

	return nil
}

// RecordSuccess records a successful request to the platform
func (cb *CircuitBreaker) RecordSuccess(platform string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	state, exists := cb.failures[platform]
	if !exists {
		cb.failures[platform] = &platformState{
			state:        CircuitClosed,
			failureCount: 0,
		}
		return
	}

	switch state.state {
	case CircuitHalfOpen:
		state.successCount++
		if state.successCount >= cb.successThreshold {
			// Enough successes, close the circuit
			state.state = CircuitClosed
			state.failureCount = 0
			state.successCount = 0
		}

	case CircuitClosed:
		// Reset failure count on success
		state.failureCount = 0

	case CircuitOpen:
		// Should not happen, but handle gracefully
		state.state = CircuitClosed
		state.failureCount = 0
	}
}

// RecordFailure records a failed request to the platform
func (cb *CircuitBreaker) RecordFailure(platform string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	state, exists := cb.failures[platform]
	if !exists {
		cb.failures[platform] = &platformState{
			state:        CircuitClosed,
			failureCount: 1,
			lastFailure:  time.Now(),
		}
		return
	}

	state.failureCount++
	state.lastFailure = time.Now()

	switch state.state {
	case CircuitClosed:
		if state.failureCount >= cb.failureThreshold {
			// Too many failures, open the circuit
			state.state = CircuitOpen
			state.openedAt = time.Now()
		}

	case CircuitHalfOpen:
		// Any failure in half-open immediately reopens the circuit
		state.state = CircuitOpen
		state.openedAt = time.Now()
		state.successCount = 0
	}
}

// GetState returns the current state of a platform's circuit
func (cb *CircuitBreaker) GetState(platform string) CircuitState {
	cb.mu.RLock()
	defer cb.mu.RUnlock()

	state, exists := cb.failures[platform]
	if !exists {
		return CircuitClosed
	}

	// Check if open circuit should transition to half-open
	if state.state == CircuitOpen && time.Since(state.openedAt) > cb.timeout {
		return CircuitHalfOpen
	}

	return state.state
}

// Reset manually resets a platform's circuit breaker
func (cb *CircuitBreaker) Reset(platform string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	if state, exists := cb.failures[platform]; exists {
		state.state = CircuitClosed
		state.failureCount = 0
		state.successCount = 0
	}
}

// ResetAll resets all circuit breakers
func (cb *CircuitBreaker) ResetAll() {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	for _, state := range cb.failures {
		state.state = CircuitClosed
		state.failureCount = 0
		state.successCount = 0
	}
}
