package http

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func hmacSign(t *testing.T, secret, method, path, query, timestamp, nonce, channel, accountID, operatorRole string, body []byte) string {
	t.Helper()
	var canonical string
	if operatorRole == "" {
		canonical = CanonicalRequestV2(method, path, query, timestamp, nonce, channel, accountID, body)
	} else {
		canonical = CanonicalRequestV2Operator(method, path, query, timestamp, nonce, channel, accountID, operatorRole, body)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

func newAuthSystemForTest(t *testing.T, secret string, maxAge time.Duration) *AuthSystem {
	t.Helper()
	if maxAge <= 0 {
		maxAge = 5 * time.Minute
	}
	return &AuthSystem{
		secret: []byte(secret),
		maxAge: maxAge,
		log:    slog.Default(),
		nonces: newNonceStore(nonceStoreCapacity, maxAge),
	}
}

func signedRequest(t *testing.T, auth *AuthSystem, method, path, rawQuery string, body []byte, channel, accountID, operatorRole string) *http.Request {
	t.Helper()
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("nonce-%d", time.Now().UnixNano()))))[:32]

	sig := hmacSign(t, string(auth.secret), method, path, rawQuery, ts, nonce, channel, accountID, operatorRole, body)

	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if rawQuery != "" {
		req.URL.RawQuery = rawQuery
	}
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", sig)
	if channel != "" {
		req.Header.Set("X-DA-Channel", channel)
	}
	if accountID != "" {
		req.Header.Set("X-DA-Account-ID", accountID)
	}
	if operatorRole != "" {
		req.Header.Set("X-DA-Operator-Role", operatorRole)
	}
	return req
}

// ---- Accept valid HMAC requests ----

func TestHMACAcceptValidWebRequest(t *testing.T) {
	secret := "test-secret-32bytes-long!!"
	auth := newAuthSystemForTest(t, secret, 0)
	var capturedCtx context.Context
	handler := auth.InternalHMACAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedCtx = r.Context()
		w.WriteHeader(http.StatusOK)
	}))

	req := signedRequest(t, auth, http.MethodGet, "/v1/web/auth/me", "", nil, "web",
		"a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", "")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	// Verify context values from the middleware in-flight context
	if capturedCtx == nil {
		t.Fatal("handler was not called")
	}
	if ch := InternalChannelFromContext(capturedCtx); ch != "web" {
		t.Errorf("channel = %q, want web", ch)
	}
	if id := InternalAccountIDFromContext(capturedCtx); id == "" {
		t.Error("account ID is empty in context")
	}
}

func TestHMACAcceptValidOperatorRequest(t *testing.T) {
	secret := "test-secret-32bytes-long!!"
	auth := newAuthSystemForTest(t, secret, 0)
	var capturedCtx context.Context
	handler := auth.InternalHMACAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedCtx = r.Context()
		w.WriteHeader(http.StatusOK)
	}))

	req := signedRequest(t, auth, http.MethodGet, "/v1/internal/operator/users", "", nil, "web",
		"a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", "admin")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	if capturedCtx == nil {
		t.Fatal("handler was not called")
	}
	if role := InternalOperatorRoleFromContext(capturedCtx); role != "admin" {
		t.Errorf("operator role = %q, want admin", role)
	}
}

// ---- Reject: bad signature ----

func TestHMACRejectBadSignature(t *testing.T) {
	secret := "test-secret-32bytes-long!!"
	auth := newAuthSystemForTest(t, secret, 0)
	handler := auth.InternalHMACAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler must not be called")
	}))

	req := signedRequest(t, auth, http.MethodGet, "/v1/web/auth/me", "", nil, "web",
		"a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", "")
	// Corrupt the signature
	req.Header.Set("X-Signature", strings.Repeat("0", sha256.Size*2))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

// ---- Reject: missing headers ----

func TestHMACRejectMissingHeaders(t *testing.T) {
	secret := "test-secret-32bytes-long!!"
	auth := newAuthSystemForTest(t, secret, 0)
	handler := auth.InternalHMACAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler must not be called")
	}))

	cases := []struct {
		name string
		setup func(*http.Request)
	}{
		{"missing X-Timestamp", func(r *http.Request) {
			r.Header.Del("X-Timestamp")
		}},
		{"missing X-Nonce", func(r *http.Request) {
			r.Header.Del("X-Nonce")
		}},
		{"missing X-Signature", func(r *http.Request) {
			r.Header.Del("X-Signature")
		}},
		{"multiple X-Timestamp", func(r *http.Request) {
			r.Header.Add("X-Timestamp", "1234567890")
		}},
		{"invalid nonce (too short)", func(r *http.Request) {
			r.Header.Set("X-Nonce", "abc123")
		}},
		{"invalid signature (non-hex)", func(r *http.Request) {
			r.Header.Set("X-Signature", strings.Repeat("g", sha256.Size*2))
		}},
		{"multiple X-DA-Channel", func(r *http.Request) {
			r.Header.Add("X-DA-Channel", "web")
		}},
		{"non-web channel", func(r *http.Request) {
			r.Header.Set("X-DA-Channel", "api")
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := signedRequest(t, auth, http.MethodGet, "/v1/web/auth/me", "", nil,
				"web", "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", "")
			tc.setup(req)

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
		})
	}
}

// ---- Reject: timestamp skew ----

func TestHMACRejectTimestampSkew(t *testing.T) {
	secret := "test-secret-32bytes-long!!"
	maxAge := 1 * time.Minute
	auth := newAuthSystemForTest(t, secret, maxAge)
	handler := auth.InternalHMACAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler must not be called")
	}))

	cases := []struct {
		name string
		ts   string
	}{
		{"too old", strconv.FormatInt(time.Now().Add(-10*time.Minute).Unix(), 10)},
		{"too far in future", strconv.FormatInt(time.Now().Add(10*time.Minute).Unix(), 10)},
		{"unparseable", "not-a-number"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := tc.ts
			nonce := fmt.Sprintf("%x", sha256.Sum256([]byte("nonce-"+tc.name)))[:32]
			sig := 	hmacSign(t, secret, http.MethodGet, "/v1/web/auth/me", "", ts, nonce, "web",
				"a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", "", nil)

			req := httptest.NewRequest(http.MethodGet, "/v1/web/auth/me", nil)
			req.Header.Set("X-Timestamp", ts)
			req.Header.Set("X-Nonce", nonce)
			req.Header.Set("X-Signature", sig)
			req.Header.Set("X-DA-Channel", "web")
			req.Header.Set("X-DA-Account-ID", "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d")

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
		})
	}
}

// ---- Reject: replay ----

func TestHMACRejectReplayNonce(t *testing.T) {
	secret := "test-secret-32bytes-long!!"
	auth := newAuthSystemForTest(t, secret, 0)
	var called int
	handler := auth.InternalHMACAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		w.WriteHeader(http.StatusOK)
	}))

	// First request — accepted.
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := fmt.Sprintf("%x", sha256.Sum256([]byte("fixed-nonce-1")))[:32]
	sig := 	hmacSign(t, secret, http.MethodGet, "/v1/web/auth/me", "", ts, nonce, "web",
		"a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", "", nil)

	req1 := httptest.NewRequest(http.MethodGet, "/v1/web/auth/me", nil)
	req1.Header.Set("X-Timestamp", ts)
	req1.Header.Set("X-Nonce", nonce)
	req1.Header.Set("X-Signature", sig)
	req1.Header.Set("X-DA-Channel", "web")
	req1.Header.Set("X-DA-Account-ID", "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d")

	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK || called != 1 {
		t.Fatalf("first request: status=%d called=%d, want 200/1", rec1.Code, called)
	}

	// Replay — rejected.
	req2 := httptest.NewRequest(http.MethodGet, "/v1/web/auth/me", nil)
	req2.Header.Set("X-Timestamp", ts)
	req2.Header.Set("X-Nonce", nonce)
	req2.Header.Set("X-Signature", sig)
	req2.Header.Set("X-DA-Channel", "web")
	req2.Header.Set("X-DA-Account-ID", "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d")

	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized || called != 1 {
		t.Fatalf("replay: status=%d called=%d, want 401/1", rec2.Code, called)
	}
}

// ---- Reject: no secret configured (fail closed) ----

func TestHMACRejectNoSecret(t *testing.T) {
	auth := newAuthSystemForTest(t, "", 0)
	handler := auth.InternalHMACAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler must not be called")
	}))

	req := signedRequest(t, &AuthSystem{secret: []byte("fake"), maxAge: 5 * time.Minute, nonces: newNonceStore(nonceStoreCapacity, 5*time.Minute), log: slog.Default()},
		http.MethodGet, "/v1/web/auth/me", "", nil, "web",
		"a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", "")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

// ---- Reject: non-web path without correct prefix ----

func TestHMACRejectWrongPathPrefix(t *testing.T) {
	secret := "test-secret-32bytes-long!!"
	auth := newAuthSystemForTest(t, secret, 0)
	handler := auth.InternalHMACAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler must not be called")
	}))

	// /v1/extract is NOT a web path or operator path
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := fmt.Sprintf("%x", sha256.Sum256([]byte("wrong-prefix")))[:32]
	sig := hmacSign(t, secret, http.MethodPost, "/v1/extract", "", ts, nonce, "web",
		"a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", "", nil)

	req := httptest.NewRequest(http.MethodPost, "/v1/extract", nil)
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", sig)
	req.Header.Set("X-DA-Channel", "web")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

// ---- Verify query string canonicalization ----

func TestHMACCanonicalQuery(t *testing.T) {
	secret := "test-secret-32bytes-long!!"
	auth := newAuthSystemForTest(t, secret, 0)
	handler := auth.InternalHMACAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := signedRequest(t, auth, http.MethodGet, "/v1/web/account/activity", "page=1&perPage=20", nil,
		"web", "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", "")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

// ---- InternalOperatorAuth gate tests ----

func TestInternalOperatorAuthRejectsNoOperatorRole(t *testing.T) {
	handler := InternalOperatorAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler must not be called")
	}))

	req := httptest.NewRequest(http.MethodGet, "/v1/internal/operator/users", nil)
	// No HMAC context — operator role is empty
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestInternalOperatorAuthRejectsNonOperator(t *testing.T) {
	handler := InternalOperatorAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler must not be called")
	}))

	req := httptest.NewRequest(http.MethodGet, "/v1/internal/operator/users", nil)
	ctx := contextWithInternalValues(req.Context(), "web", "user-id", "user", "192.168.1.1")
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestInternalOperatorAuthAcceptsModerator(t *testing.T) {
	handler := InternalOperatorAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/v1/internal/operator/users", nil)
	ctx := contextWithInternalValues(req.Context(), "web", "user-id", "moderator", "192.168.1.1")
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

func TestInternalOperatorAuthAcceptsAdmin(t *testing.T) {
	handler := InternalOperatorAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/v1/internal/operator/users", nil)
	ctx := contextWithInternalValues(req.Context(), "web", "user-id", "admin", "192.168.1.1")
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

// contextWithInternalValues creates a context with HMAC-verified context values for testing.
func contextWithInternalValues(parent context.Context, channel, accountID, operatorRole, clientIP string) context.Context {
	ctx := parent
	if channel != "" {
		ctx = context.WithValue(ctx, internalChannelKey, channel)
	}
	if accountID != "" {
		ctx = context.WithValue(ctx, internalAccountIDKey, accountID)
	}
	if operatorRole != "" {
		ctx = context.WithValue(ctx, internalOperatorRoleKey, operatorRole)
	}
	if clientIP != "" {
		ctx = context.WithValue(ctx, internalClientIPKey, clientIP)
	}
	return ctx
}
