package engine

import (
	"errors"
	"fmt"
	"sync"
)

// ResourceLimitKind identifies which engine resource is saturated.
type ResourceLimitKind string

const (
	LimitGlobal    ResourceLimitKind = "global"
	LimitPrincipal ResourceLimitKind = "principal"
	LimitHost      ResourceLimitKind = "host"
)

// ResourceLimitError is a typed queue/resource exhaustion error.
type ResourceLimitError struct {
	Kind    ResourceLimitKind
	Message string
	Limit   int
}

func (e *ResourceLimitError) Error() string {
	return fmt.Sprintf("engine: %s resource limit reached: %s (limit %d)", e.Kind, e.Message, e.Limit)
}

// ErrQueueTimeout is returned when a task cannot acquire capacity within the
// bounded queue deadline.
var ErrQueueTimeout = errors.New("engine: queue timeout")

// ResourceLimiter enforces bounded global/principal/host capacity with typed
// errors. The download engine already owns its server-wide queue; principal
// and host counters are enforced here.
type ResourceLimiter struct {
	mu           sync.Mutex
	principal    map[string]int
	host         map[string]int
	capPrincipal int
	capHost      int
	acquired     int
	capTotal     int
}

// NewResourceLimiter creates a limiter with bounded per-principal, per-host,
// and total capacity.
func NewResourceLimiter(capPrincipal, capHost, capTotal int) *ResourceLimiter {
	if capPrincipal < 1 {
		capPrincipal = 8
	}
	if capHost < 1 {
		capHost = 4
	}
	if capTotal < 1 {
		capTotal = 20
	}
	return &ResourceLimiter{
		principal:    make(map[string]int),
		host:         make(map[string]int),
		capPrincipal: capPrincipal,
		capHost:      capHost,
		capTotal:     capTotal,
	}
}

// Acquire reserves capacity for principal and host. Returns a typed
// ResourceLimitError when any bound is exceeded.
func (l *ResourceLimiter) Acquire(principal, host string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.acquired >= l.capTotal {
		return &ResourceLimitError{Kind: LimitGlobal, Limit: l.capTotal, Message: "server-wide download capacity reached"}
	}
	if principal != "" {
		if l.principal[principal] >= l.capPrincipal {
			return &ResourceLimitError{Kind: LimitPrincipal, Limit: l.capPrincipal, Message: "per-principal download capacity reached"}
		}
		l.principal[principal]++
	}
	if host != "" {
		if l.host[host] >= l.capHost {
			return &ResourceLimitError{Kind: LimitHost, Limit: l.capHost, Message: "per-host download capacity reached"}
		}
		l.host[host]++
	}
	l.acquired++
	return nil
}

// Release frees capacity for principal and host.
func (l *ResourceLimiter) Release(principal, host string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if principal != "" {
		if v := l.principal[principal]; v > 0 {
			l.principal[principal] = v - 1
		}
	}
	if host != "" {
		if v := l.host[host]; v > 0 {
			l.host[host] = v - 1
		}
	}
	if l.acquired > 0 {
		l.acquired--
	}
}
