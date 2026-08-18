package http

import (
	"strings"
	"testing"
)

func TestAuthLoginLimiterFailsClosedAtCapacity(t *testing.T) {
	limiter := newAuthLimiter(3, 2)

	// Fill to capacity with distinct keys.
	if !limiter.Allow("key-a") {
		t.Fatal("key-a should be allowed initially")
	}
	if !limiter.Allow("key-b") {
		t.Fatal("key-b should be allowed initially")
	}
	if !limiter.Allow("key-c") {
		t.Fatal("key-c should be allowed initially")
	}

	// Exceeds capacity: new key fails closed.
	if limiter.Allow("key-d") {
		t.Fatal("key-d should fail closed when at capacity")
	}
}

func TestAuthLoginLimiterLimitPerKey(t *testing.T) {
	limiter := newAuthLimiter(100, 3)

	for i := 0; i < 3; i++ {
		if !limiter.Allow("same-key") {
			t.Fatalf("attempt %d should be allowed (limit is 3)", i+1)
		}
	}
	if limiter.Allow("same-key") {
		t.Fatal("attempt 4 should be rejected")
	}

	// Different key is not affected.
	if !limiter.Allow("other-key") {
		t.Fatal("other key should remain allowed")
	}
}

func TestAuthLimiterResetClearsKey(t *testing.T) {
	limiter := newAuthLimiter(100, 2)

	if !limiter.Allow("key") {
		t.Fatal("first allow should pass")
	}
	if !limiter.Allow("key") {
		t.Fatal("second allow should pass (limit reached)")
	}
	if limiter.Allow("key") {
		t.Fatal("third allow should be rejected")
	}

	limiter.Reset("key")
	if !limiter.Allow("key") {
		t.Fatal("after reset the key should be allowed again")
	}
}

func TestAuthLimitKeyPrivacySafe(t *testing.T) {
	k1 := authLimitKey("user@example.com", "192.168.1.1")
	k2 := authLimitKey("user@example.com", "192.168.1.2")
	k3 := authLimitKey("other@example.com", "192.168.1.1")

	if k1 == k2 {
		t.Fatal("different clients must produce different keys")
	}
	if k1 == k3 {
		t.Fatal("different identifiers must produce different keys")
	}
	if strings.Contains(k1, "user@example.com") || strings.Contains(k1, "192.168.1.1") {
		t.Fatal("raw identifier/client must never appear in the derived key")
	}
}

func TestCompareDummyHashExecutes(t *testing.T) {
	// The dummy-hash path must always execute a bcrypt comparison without
	// panicking, regardless of input.
	if compareDummyHash("any-password") {
		t.Fatal("dummy comparison must never succeed for an unknown password")
	}
	if compareDummyHash("") {
		t.Fatal("empty password must never match the dummy hash")
	}
}
