package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"fetchmoona/internal/config"
)

func newTestAuth(t *testing.T) *AuthSystem {
	t.Helper()
	cfg := config.Config{
		APIKey:     "test-api-key-123",
		HMACSecret: "test-hmac-secret-456",
		HMACMaxAge: 5 * time.Minute,
	}
	return NewAuthSystem(cfg, slog.New(slog.NewTextHandler(&strings.Builder{}, nil)))
}

func signRequest(method, path, timestamp, nonce, body, secret string) string {
	payload := method + ":" + path + ":" + timestamp + ":" + nonce + ":" + body
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

func TestNonceStore_RejectReplay(t *testing.T) {
	store := newNonceStore(100, time.Minute)
	nonce := "abc123"

	assert.True(t, store.check(nonce))
	assert.False(t, store.check(nonce)) // second time should fail
}

func TestNonceStore_DifferentNoncesAllowed(t *testing.T) {
	store := newNonceStore(100, time.Minute)
	assert.True(t, store.check("nonce1"))
	assert.True(t, store.check("nonce2"))
	assert.True(t, store.check("nonce3"))
}

func TestNonceStore_PurgeExpired(t *testing.T) {
	// maxAge is 50ms. Store "old", wait for it to expire, then force a purge.
	store := newNonceStore(100, 50*time.Millisecond)
	store.check("old")

	// Set lastPurge far back so the next check triggers a purge.
	store.mu.Lock()
	store.lastPurge = time.Now().Add(-2 * time.Minute)
	store.mu.Unlock()

	// Wait for "old" to actually expire (> 50ms).
	time.Sleep(60 * time.Millisecond)

	// This triggers purge, which should remove "old".
	store.check("new")

	// "old" should have been purged.
	assert.True(t, store.check("old"))
}

func TestNonceStore_FailClosedAtCapacity(t *testing.T) {
	store := newNonceStore(2, time.Hour)
	store.check("a")
	store.check("b")
	// Store is full, next check should fail (after purge attempt, but entries not expired)
	assert.False(t, store.check("c"))
}

func TestNonce_TooShort(t *testing.T) {
	auth := newTestAuth(t)
	middleware := auth.Middleware()
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	nonce := "short"
	ts := fmt.Sprintf("%d", time.Now().Unix())

	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	req.Header.Set("X-API-Key", "test-api-key-123")
	req.Header.Set("X-Session-Token", GetSessionToken())
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Timestamp", ts)

	payload := "GET:/api/v1/health:" + ts + ":" + nonce + ":"
	mac := hmac.New(sha256.New, []byte("test-hmac-secret-456"))
	mac.Write([]byte(payload))
	req.Header.Set("X-Signature", hex.EncodeToString(mac.Sum(nil)))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid nonce format")
}

func TestNonce_TooLong(t *testing.T) {
	auth := newTestAuth(t)
	middleware := auth.Middleware()
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	longNonce := strings.Repeat("a", 65)
	ts := fmt.Sprintf("%d", time.Now().Unix())

	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	req.Header.Set("X-API-Key", "test-api-key-123")
	req.Header.Set("X-Session-Token", GetSessionToken())
	req.Header.Set("X-Nonce", longNonce)
	req.Header.Set("X-Signature", "fakesig")
	req.Header.Set("X-Timestamp", ts)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid nonce format")
}

func TestTimestamp_Expired(t *testing.T) {
	auth := newTestAuth(t)
	middleware := auth.Middleware()
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	nonce := "validnonce12345678"
	// Timestamp from 10 minutes ago (beyond 5 min default max age)
	oldTS := time.Now().Add(-10 * time.Minute).Unix()
	oldTSStr := fmt.Sprintf("%d", oldTS)

	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	req.Header.Set("X-API-Key", "test-api-key-123")
	req.Header.Set("X-Session-Token", GetSessionToken())
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Timestamp", oldTSStr)

	payload := "GET:/api/v1/health:" + oldTSStr + ":" + nonce + ":"
	mac := hmac.New(sha256.New, []byte("test-hmac-secret-456"))
	mac.Write([]byte(payload))
	req.Header.Set("X-Signature", hex.EncodeToString(mac.Sum(nil)))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "request expired")
}

func TestTimestamp_Future(t *testing.T) {
	auth := newTestAuth(t)
	middleware := auth.Middleware()
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	nonce := "validnonce12345678"
	// Timestamp 10 minutes in the future
	futureTS := time.Now().Add(10 * time.Minute).Unix()
	futureTSStr := fmt.Sprintf("%d", futureTS)

	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	req.Header.Set("X-API-Key", "test-api-key-123")
	req.Header.Set("X-Session-Token", GetSessionToken())
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Timestamp", futureTSStr)

	payload := "GET:/api/v1/health:" + futureTSStr + ":" + nonce + ":"
	mac := hmac.New(sha256.New, []byte("test-hmac-secret-456"))
	mac.Write([]byte(payload))
	req.Header.Set("X-Signature", hex.EncodeToString(mac.Sum(nil)))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "request expired")
}

func TestHMAC_WrongSecret(t *testing.T) {
	auth := newTestAuth(t)
	middleware := auth.Middleware()
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	nonce := "validnonce12345678"
	ts := fmt.Sprintf("%d", time.Now().Unix())

	// Sign with wrong secret
	payload := "GET:/api/v1/health:" + ts + ":" + nonce + ":"
	mac := hmac.New(sha256.New, []byte("wrong-secret"))
	mac.Write([]byte(payload))

	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	req.Header.Set("X-API-Key", "test-api-key-123")
	req.Header.Set("X-Session-Token", GetSessionToken())
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("X-Timestamp", ts)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid signature")
}

func TestHMAC_InvalidTimestamp(t *testing.T) {
	auth := newTestAuth(t)
	middleware := auth.Middleware()
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	nonce := "validnonce12345678"

	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	req.Header.Set("X-API-Key", "test-api-key-123")
	req.Header.Set("X-Session-Token", GetSessionToken())
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", "fakesig")
	req.Header.Set("X-Timestamp", "not-a-number")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid timestamp")
}

func TestChallenge_VerifyOnce(t *testing.T) {
	store := newChallengeStore(30 * time.Second)
	challenge := store.issue()
	require.NotEmpty(t, challenge)

	// First verify should succeed (single-use).
	assert.True(t, store.verify(challenge))
	// Second verify should fail (already consumed).
	assert.False(t, store.verify(challenge))
}

func TestChallenge_VerifyExpired(t *testing.T) {
	store := newChallengeStore(10 * time.Millisecond)
	challenge := store.issue()
	time.Sleep(20 * time.Millisecond)

	// Challenge should be expired.
	assert.False(t, store.verify(challenge))
}

func TestChallenge_VerifyUnknown(t *testing.T) {
	store := newChallengeStore(time.Minute)
	assert.False(t, store.verify("nonexistent-challenge"))
}

func TestMissingAPIKey(t *testing.T) {
	auth := newTestAuth(t)
	middleware := auth.Middleware()
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	// No X-API-Key header
	req.Header.Set("X-Session-Token", GetSessionToken())

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "missing API key")
}

func TestMissingSessionToken(t *testing.T) {
	auth := newTestAuth(t)
	middleware := auth.Middleware()
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	req.Header.Set("X-API-Key", "test-api-key-123")
	// No X-Session-Token header

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "missing session token")
}

func TestMissingNonce(t *testing.T) {
	auth := newTestAuth(t)
	middleware := auth.Middleware()
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	req.Header.Set("X-API-Key", "test-api-key-123")
	req.Header.Set("X-Session-Token", GetSessionToken())
	// No X-Nonce header

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "missing nonce")
}

func TestMissingSignature(t *testing.T) {
	auth := newTestAuth(t)
	middleware := auth.Middleware()
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	nonce := "validnonce12345678"
	ts := fmt.Sprintf("%d", time.Now().Unix())

	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	req.Header.Set("X-API-Key", "test-api-key-123")
	req.Header.Set("X-Session-Token", GetSessionToken())
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Timestamp", ts)
	// No X-Signature header

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "missing signature headers")
}

func TestMissingTimestamp(t *testing.T) {
	auth := newTestAuth(t)
	middleware := auth.Middleware()
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	nonce := "validnonce12345678"

	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	req.Header.Set("X-API-Key", "test-api-key-123")
	req.Header.Set("X-Session-Token", GetSessionToken())
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", "fakesig")
	// No X-Timestamp header

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "missing signature headers")
}

func TestPublicEndpoints_ExemptFromAuth(t *testing.T) {
	auth := newTestAuth(t)
	middleware := auth.Middleware()
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	publicPaths := []string{"/health", "/api/v1/auth/challenge", "/api/v1/auth/session"}
	for _, path := range publicPaths {
		req := httptest.NewRequest("GET", path, nil)
		// No auth headers at all
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code, "path %s should be public", path)
	}
}

func TestChallenge_InvalidSolution(t *testing.T) {
	auth := newTestAuth(t)
	middleware := auth.Middleware()
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Get a valid challenge first.
	challengeReq := httptest.NewRequest("GET", "/api/v1/auth/challenge", nil)
	challengeRec := httptest.NewRecorder()
	auth.ChallengeHandler().ServeHTTP(challengeRec, challengeReq)

	// Extract challenge from response.
	body := challengeRec.Body.String()
	start := strings.Index(body, `"challenge":"`)
	require.True(t, start >= 0, "should have challenge in response")
	start += len(`"challenge":"`)
	end := strings.Index(body[start:], `"`)
	require.True(t, end >= 0, "should close challenge string")
	challenge := body[start : start+end]

	nonce := "validnonce12345678"
	ts := fmt.Sprintf("%d", time.Now().Unix())
	sig := signRequest("GET", "/api/v1/health", ts, nonce, "", "test-hmac-secret-456")

	req := httptest.NewRequest("GET", "/api/v1/health", nil)
	req.Header.Set("X-API-Key", "test-api-key-123")
	req.Header.Set("X-Session-Token", GetSessionToken())
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", sig)
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Challenge", challenge)
	req.Header.Set("X-Challenge-Solution", "wrong-solution")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid challenge solution")
}
