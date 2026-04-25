package circuitbreaker

import (
	"fetchmoona/internal/extract"
	"sync"
	"time"
)

type state int

const (
	stateClosed   state = iota // normal operation
	stateOpen                  // failing, reject calls
	stateHalfOpen              // testing recovery
)

type CircuitBreaker interface {
	Call(platform string, fn func() error) error
}

type breaker struct {
	mu               sync.Mutex
	states           map[string]*entry
	failureThreshold int
	timeout          time.Duration
	halfOpenRequests int
}

type entry struct {
	state            state
	failures         int
	halfOpenSent     int
	halfOpenComplete int
	openedAt         time.Time
}

func New() CircuitBreaker {
	return &breaker{
		states:           make(map[string]*entry),
		failureThreshold: 5,
		timeout:          30 * time.Second,
		halfOpenRequests: 3,
	}
}

func (b *breaker) get(platform string) *entry {
	e, ok := b.states[platform]
	if !ok {
		e = &entry{state: stateClosed}
		b.states[platform] = e
	}
	return e
}

func (b *breaker) Call(platform string, fn func() error) error {
	b.mu.Lock()
	e := b.get(platform)

	switch e.state {
	case stateOpen:
		if time.Since(e.openedAt) >= b.timeout {
			e.state = stateHalfOpen
			e.halfOpenSent = 0
			e.halfOpenComplete = 0
		} else {
			b.mu.Unlock()
			return extract.Wrap(extract.KindUpstreamFailure, "service unavailable: circuit open for "+platform, nil)
		}
	case stateHalfOpen:
		if e.halfOpenSent >= b.halfOpenRequests {
			// Limit reached - check if we should close or reject
			if e.halfOpenComplete >= b.halfOpenRequests {
				// All completed successfully, close circuit
				e.state = stateClosed
				e.halfOpenSent = 0
				e.halfOpenComplete = 0
				// Continue with this request in closed state
			} else {
				// Still evaluating previous requests - reject
				b.mu.Unlock()
				return extract.Wrap(extract.KindUpstreamFailure, "service unavailable: circuit open for "+platform, nil)
			}
		} else {
			// Under limit, allow and increment
			e.halfOpenSent++
		}
	}
	b.mu.Unlock()

	err := fn()

	b.mu.Lock()
	defer b.mu.Unlock()
	e = b.get(platform)

	if err != nil {
		e.failures++
		if e.state == stateHalfOpen || e.failures >= b.failureThreshold {
			e.state = stateOpen
			e.openedAt = time.Now()
			e.failures = 0
		}
	} else {
		e.failures = 0
		if e.state == stateHalfOpen {
			e.halfOpenComplete++
		} else if e.state == stateClosed {
			// Already closed, keep it closed
		} else {
			e.state = stateClosed
		}
	}
	return err
}
