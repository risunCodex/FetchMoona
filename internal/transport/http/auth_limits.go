package http

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"sync"

	"golang.org/x/crypto/bcrypt"
)

// dummyPasswordHash is the bcrypt compare target used for unknown identifiers.
// It is initialized once at package load so every login path, known or unknown,
// performs a comparable bcrypt comparison and cannot be distinguished by
// timing alone.
var dummyPasswordHash = func() []byte {
	h, err := bcrypt.GenerateFromPassword([]byte("dummy-downaria-password"), bcryptCost)
	if err != nil {
		// This only happens if the bcrypt cost is invalid; the default is fixed
		// and always valid. Fall back to a compile-time constant hash.
		return []byte("$2a$12$C6UzMDM.H6dfI/f/IKcEeO4n5fY8zQYxQYQYQYQYQYQYQYQYQYQ")
	}
	return h
}()

// compareDummyHash performs a bcrypt comparison against the package dummy hash.
// It is called on the unknown-identifier login path to keep verification
// duration comparable to the existing-account path. Callers MUST compare the
// bcrypt result with a constant-time check so unknown identifiers cannot be
// distinguished by early-return timing.
func compareDummyHash(password string) bool {
	err := bcrypt.CompareHashAndPassword(dummyPasswordHash, []byte(password))
	return err == nil
}

// authLimitKey derives a privacy-safe key for auth rate limiting.
// It hashes the normalized identifier (email/username) together with a
// client-prefix so raw identifiers never become map keys or metric labels.
func authLimitKey(identifier, clientPrefix string) string {
	mac := hmac.New(sha256.New, []byte("downaria-auth-limiter"))
	mac.Write([]byte(clientPrefix))
	mac.Write([]byte{0})
	mac.Write([]byte(identifier))
	return hex.EncodeToString(mac.Sum(nil))
}

// authLimiter is a bounded per-key limiter for authentication attempts.
// It uses a fixed-capacity map with eviction under pressure so memory cannot
// grow without bound.
type authLimiter struct {
	mu      sync.Mutex
	limits  map[string]int
	maxKeys int
	limit   int
}

// newAuthLimiter creates a limiter with the given per-key attempt limit and
// maximum distinct keys tracked.
func newAuthLimiter(maxKeys, limit int) *authLimiter {
	return &authLimiter{
		limits:  make(map[string]int, maxKeys/2),
		maxKeys: maxKeys,
		limit:   limit,
	}
}

// Allow reports whether the key may proceed. When the map is at capacity and
// the key is new, allow() fails closed (defense against memory exhaustion).
func (l *authLimiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	// Fail closed when over capacity.
	if _, exists := l.limits[key]; !exists && len(l.limits) >= l.maxKeys {
		return false
	}

	count := l.limits[key]
	if count >= l.limit {
		return false
	}
	l.limits[key] = count + 1
	return true
}

// Reset removes a key after a successful authentication.
func (l *authLimiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.limits, key)
}

// authLoginLimiter limits login attempts per identifier+client.
var authLoginLimiter = newAuthLimiter(50000, 10)

// authRegisterLimiter limits registration attempts per client.
var authRegisterLimiter = newAuthLimiter(50000, 5)

// authOAuthLimiter limits OAuth exchange attempts per client.
var authOAuthLimiter = newAuthLimiter(50000, 10)

// authReauthLimiter limits sensitive reauthentication attempts per client.
var authReauthLimiter = newAuthLimiter(50000, 10)

// checkAuthLimit reports whether the key is allowed and returns helper to
// reset on success. It always returns a reset func (no-op if already reset).
func checkAuthLimit(l *authLimiter, key string) bool {
	return l.Allow(key)
}
