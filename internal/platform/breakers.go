package platform

import (
	"sync"
	"time"
)

// BreakerRegistry manages circuit breakers for all platforms.
type BreakerRegistry struct {
	mu          sync.RWMutex
	breakers    map[string]*CircuitBreaker
	maxFailures int
	cooldown    time.Duration
}

// NewBreakerRegistry creates a registry with shared defaults for new breakers.
func NewBreakerRegistry(maxFailures int, cooldown time.Duration) *BreakerRegistry {
	if maxFailures <= 0 {
		maxFailures = 5
	}
	if cooldown <= 0 {
		cooldown = 30 * time.Second
	}
	return &BreakerRegistry{
		breakers:    make(map[string]*CircuitBreaker),
		maxFailures: maxFailures,
		cooldown:    cooldown,
	}
}

// Get returns the circuit breaker for the given platform, creating one if it
// does not exist yet.
func (r *BreakerRegistry) Get(platform string) *CircuitBreaker {
	r.mu.RLock()
	cb, ok := r.breakers[platform]
	r.mu.RUnlock()
	if ok {
		return cb
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	// Double-check after acquiring write lock.
	if cb, ok = r.breakers[platform]; ok {
		return cb
	}
	cb = NewCircuitBreaker(platform, r.maxFailures, r.cooldown)
	r.breakers[platform] = cb
	return cb
}

// Stats returns the current state of all registered breakers.
func (r *BreakerRegistry) Stats() map[string]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]string, len(r.breakers))
	for name, cb := range r.breakers {
		out[name] = cb.State()
	}
	return out
}
