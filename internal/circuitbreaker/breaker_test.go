package circuitbreaker

import (
	"errors"
	"fetchmoona/internal/extract"
	"testing"
	"time"
)

var errFake = errors.New("fake error")

func call(cb CircuitBreaker, fail bool) error {
	return cb.Call("test", func() error {
		if fail {
			return errFake
		}
		return nil
	})
}

func isOpen(err error) bool {
	return extract.IsKind(err, extract.KindUpstreamFailure)
}

func TestClosedToOpen(t *testing.T) {
	cb := New()
	// 4 failures should keep circuit closed
	for i := 0; i < 4; i++ {
		if err := call(cb, true); !errors.Is(err, errFake) {
			t.Fatalf("expected errFake, got %v", err)
		}
	}
	// 5th failure trips the breaker
	if err := call(cb, true); !errors.Is(err, errFake) {
		t.Fatalf("expected errFake on 5th failure, got %v", err)
	}
	// next call should be rejected (circuit open)
	if err := call(cb, false); !isOpen(err) {
		t.Fatalf("expected circuit open error, got %v", err)
	}
}

func TestOpenToHalfOpen(t *testing.T) {
	b := &breaker{
		states:           make(map[string]*entry),
		failureThreshold: 1,
		timeout:          10 * time.Millisecond,
		halfOpenRequests: 3,
	}
	// trip the breaker
	_ = b.Call("p", func() error { return errFake })
	// circuit is open
	if err := b.Call("p", func() error { return nil }); !isOpen(err) {
		t.Fatal("expected open circuit")
	}
	// wait for timeout
	time.Sleep(20 * time.Millisecond)
	// now should be half-open: call passes through
	if err := b.Call("p", func() error { return nil }); err != nil {
		t.Fatalf("expected nil in half-open, got %v", err)
	}
}

func TestHalfOpenSuccessCloses(t *testing.T) {
	b := &breaker{
		states:           make(map[string]*entry),
		failureThreshold: 1,
		timeout:          10 * time.Millisecond,
		halfOpenRequests: 3,
	}
	_ = b.Call("p", func() error { return errFake })
	time.Sleep(20 * time.Millisecond)
	// 3 successes in half-open should close the circuit
	for i := 0; i < 3; i++ {
		if err := b.Call("p", func() error { return nil }); err != nil {
			t.Fatalf("unexpected error in half-open: %v", err)
		}
	}
	// circuit should be closed now — normal call works
	if err := b.Call("p", func() error { return nil }); err != nil {
		t.Fatalf("expected closed circuit, got %v", err)
	}
}

func TestHalfOpenFailureReopens(t *testing.T) {
	b := &breaker{
		states:           make(map[string]*entry),
		failureThreshold: 1,
		timeout:          10 * time.Millisecond,
		halfOpenRequests: 3,
	}
	_ = b.Call("p", func() error { return errFake })
	time.Sleep(20 * time.Millisecond)
	// failure in half-open re-opens
	if err := b.Call("p", func() error { return errFake }); !errors.Is(err, errFake) {
		t.Fatalf("expected errFake, got %v", err)
	}
	if err := b.Call("p", func() error { return nil }); !isOpen(err) {
		t.Fatal("expected circuit to be open again")
	}
}

func TestHalfOpenRequestLimit(t *testing.T) {
	b := &breaker{
		states:           make(map[string]*entry),
		failureThreshold: 1,
		timeout:          10 * time.Millisecond,
		halfOpenRequests: 2,
	}
	_ = b.Call("p", func() error { return errFake })
	time.Sleep(20 * time.Millisecond)
	// 2 allowed through
	for i := 0; i < 2; i++ {
		_ = b.Call("p", func() error { return nil })
	}
	// 3rd should work (circuit closed after 2 successes)
	if err := b.Call("p", func() error { return nil }); err != nil {
		t.Fatalf("expected closed circuit, got %v", err)
	}
}
