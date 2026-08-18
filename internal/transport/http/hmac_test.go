package http

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fetchmoona/internal/accounts"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var signedRequestSequence atomic.Uint64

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
		keyring:   map[string][]byte{"active": []byte(secret)},
		activeKID: "active",
		maxAge:    maxAge,
		log:       slog.Default(),
		nonces:    newNonceStore(nonceStoreCapacity, maxAge),
	}
}

func signedRequest(t *testing.T, auth *AuthSystem, method, path, rawQuery string, body []byte, channel, accountID, operatorRole string) *http.Request {
	t.Helper()
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonceSource := fmt.Sprintf("nonce-%d-%d", time.Now().UnixNano(), signedRequestSequence.Add(1))
	nonce := fmt.Sprintf("%x", sha256.Sum256([]byte(nonceSource)))[:32]

	secret := auth.keyring[auth.activeKID]
	sig := hmacSign(t, string(secret), method, path, rawQuery, ts, nonce, channel, accountID, operatorRole, body)

	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if rawQuery != "" {
		req.URL.RawQuery = rawQuery
	}
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", sig)
	req.Header.Set("X-DA-Key-ID", auth.activeKID)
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
	secret := "0123456789abcdef0123456789abcdef"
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
	secret := "0123456789abcdef0123456789abcdef"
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
	secret := "0123456789abcdef0123456789abcdef"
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
	secret := "0123456789abcdef0123456789abcdef"
	auth := newAuthSystemForTest(t, secret, 0)
	handler := auth.InternalHMACAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler must not be called")
	}))

	cases := []struct {
		name  string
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
	secret := "0123456789abcdef0123456789abcdef"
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
			sig := hmacSign(t, secret, http.MethodGet, "/v1/web/auth/me", "", ts, nonce, "web",
				"a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", "", nil)

			req := httptest.NewRequest(http.MethodGet, "/v1/web/auth/me", nil)
			req.Header.Set("X-Timestamp", ts)
			req.Header.Set("X-Nonce", nonce)
			req.Header.Set("X-Signature", sig)
			req.Header.Set("X-DA-Key-ID", "active")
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
	secret := "0123456789abcdef0123456789abcdef"
	auth := newAuthSystemForTest(t, secret, 0)
	var called int
	handler := auth.InternalHMACAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		w.WriteHeader(http.StatusOK)
	}))

	// First request — accepted.
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := fmt.Sprintf("%x", sha256.Sum256([]byte("fixed-nonce-1")))[:32]
	sig := hmacSign(t, secret, http.MethodGet, "/v1/web/auth/me", "", ts, nonce, "web",
		"a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", "", nil)

	req1 := httptest.NewRequest(http.MethodGet, "/v1/web/auth/me", nil)
	req1.Header.Set("X-Timestamp", ts)
	req1.Header.Set("X-Nonce", nonce)
	req1.Header.Set("X-Signature", sig)
	req1.Header.Set("X-DA-Key-ID", "active")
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
	req2.Header.Set("X-DA-Key-ID", "active")
	req2.Header.Set("X-DA-Channel", "web")
	req2.Header.Set("X-DA-Account-ID", "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d")

	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized || called != 1 {
		t.Fatalf("replay: status=%d called=%d, want 401/1", rec2.Code, called)
	}
}

// ---- Reject: invalid keyring configured (fail closed) ----

func TestHMACRejectInvalidKeyring(t *testing.T) {
	auth := newAuthSystemForTest(t, "", 0)
	handler := auth.InternalHMACAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler must not be called")
	}))

	req := signedRequest(t, &AuthSystem{keyring: map[string][]byte{"active": []byte("fake")}, activeKID: "active", maxAge: 5 * time.Minute, nonces: newNonceStore(nonceStoreCapacity, 5*time.Minute), log: slog.Default()},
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
	secret := "0123456789abcdef0123456789abcdef"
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
	req.Header.Set("X-DA-Key-ID", "active")
	req.Header.Set("X-DA-Channel", "web")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

// ---- Verify query string canonicalization ----

func TestHMACCanonicalQuery(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"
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

// ---- InternalOperatorAuth current-authority tests ----

type operatorAuthorityStoreStub struct {
	user        accounts.User
	err         error
	calls       int
	requestedID string
}

func (s *operatorAuthorityStoreStub) GetUser(_ context.Context, userID string) (accounts.User, error) {
	s.calls++
	s.requestedID = userID
	return s.user, s.err
}

func TestInternalOperatorAuthUsesCurrentAccountAuthority(t *testing.T) {
	const accountID = "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d"
	tests := []struct {
		name       string
		channel    string
		accountID  string
		signedRole string
		user       accounts.User
		storeErr   error
		wantStatus int
		wantLookup bool
	}{
		{name: "current admin", channel: "web", accountID: accountID, signedRole: "admin", user: accounts.User{ID: accountID, Role: accounts.UserRoleAdmin, Status: accounts.UserActive}, wantStatus: http.StatusNoContent, wantLookup: true},
		{name: "current moderator", channel: "web", accountID: accountID, signedRole: "moderator", user: accounts.User{ID: accountID, Role: accounts.UserRoleModerator, Status: accounts.UserActive}, wantStatus: http.StatusNoContent, wantLookup: true},
		{name: "free user with elevated claim", channel: "web", accountID: accountID, signedRole: "admin", user: accounts.User{ID: accountID, Role: accounts.UserRoleUser, Status: accounts.UserActive}, wantStatus: http.StatusForbidden, wantLookup: true},
		{name: "stale pre-promotion claim", channel: "web", accountID: accountID, signedRole: "moderator", user: accounts.User{ID: accountID, Role: accounts.UserRoleAdmin, Status: accounts.UserActive}, wantStatus: http.StatusForbidden, wantLookup: true},
		{name: "stale pre-demotion claim", channel: "web", accountID: accountID, signedRole: "admin", user: accounts.User{ID: accountID, Role: accounts.UserRoleModerator, Status: accounts.UserActive}, wantStatus: http.StatusForbidden, wantLookup: true},
		{name: "suspended", channel: "web", accountID: accountID, signedRole: "admin", user: accounts.User{ID: accountID, Role: accounts.UserRoleAdmin, Status: accounts.UserSuspended}, wantStatus: http.StatusForbidden, wantLookup: true},
		{name: "banned", channel: "web", accountID: accountID, signedRole: "admin", user: accounts.User{ID: accountID, Role: accounts.UserRoleAdmin, Status: accounts.UserBanned}, wantStatus: http.StatusForbidden, wantLookup: true},
		{name: "missing account", channel: "web", signedRole: "admin", wantStatus: http.StatusUnauthorized},
		{name: "missing signed role", channel: "web", accountID: accountID, user: accounts.User{ID: accountID, Role: accounts.UserRoleAdmin, Status: accounts.UserActive}, wantStatus: http.StatusForbidden},
		{name: "wrong channel", channel: "api", accountID: accountID, signedRole: "admin", wantStatus: http.StatusUnauthorized},
		{name: "not found", channel: "web", accountID: accountID, signedRole: "admin", storeErr: accounts.ErrUserNotFound, wantStatus: http.StatusForbidden, wantLookup: true},
		{name: "store failure", channel: "web", accountID: accountID, signedRole: "admin", storeErr: fmt.Errorf("database unavailable"), wantStatus: http.StatusServiceUnavailable, wantLookup: true},
	}

	forbiddenBody := ""
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &operatorAuthorityStoreStub{user: tt.user, err: tt.storeErr}
			var logOutput bytes.Buffer
			log := slog.New(slog.NewTextHandler(&logOutput, nil))
			called := false
			handler := InternalOperatorAuth(store, log)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				actor, ok := InternalOperatorActorFromContext(r.Context())
				if !ok {
					t.Fatal("authoritative operator actor missing from context")
				}
				if actor.UserID != tt.user.ID || actor.Role != tt.user.Role {
					t.Fatalf("actor = %+v, want user ID %q and role %q", actor, tt.user.ID, tt.user.Role)
				}
				w.WriteHeader(http.StatusNoContent)
			}))

			req := httptest.NewRequest(http.MethodGet, "/v1/internal/operator/users", nil)
			req = req.WithContext(contextWithInternalValues(req.Context(), tt.channel, tt.accountID, tt.signedRole, "192.168.1.1"))
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tt.wantStatus, rec.Body.String())
			}
			if tt.wantStatus == http.StatusForbidden {
				if forbiddenBody == "" {
					forbiddenBody = rec.Body.String()
				} else if rec.Body.String() != forbiddenBody {
					t.Fatalf("forbidden response differs by account state: got %q, want %q", rec.Body.String(), forbiddenBody)
				}
			}
			if called != (tt.wantStatus == http.StatusNoContent) {
				t.Fatalf("downstream called = %v, status = %d", called, tt.wantStatus)
			}
			if (store.calls == 1) != tt.wantLookup {
				t.Fatalf("store calls = %d, want lookup %v", store.calls, tt.wantLookup)
			}
			if tt.wantLookup && store.requestedID != tt.accountID {
				t.Fatalf("lookup ID = %q, want %q", store.requestedID, tt.accountID)
			}
			if strings.Contains(logOutput.String(), accountID) || strings.Contains(logOutput.String(), "database unavailable") {
				t.Fatalf("authority log leaked account or store details: %s", logOutput.String())
			}
		})
	}
}

type operatorRouteAuthorityStore struct {
	accounts.Repository
	accounts.RuntimeTaskStore
	calls int
}

func (s *operatorRouteAuthorityStore) GetUser(context.Context, string) (accounts.User, error) {
	s.calls++
	return accounts.User{}, fmt.Errorf("store unavailable")
}

func TestAllOperatorRoutesUseRepositoryBackedAuthority(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef"
	store := &operatorRouteAuthorityStore{}
	var logOutput bytes.Buffer
	server := &Server{
		cfg:   Config{HMACKeyring: map[string][]byte{"active": []byte(secret)}, HMACActiveKID: "active", HMACMaxAge: time.Minute, BodySizeLimitMB: 1},
		log:   slog.New(slog.NewTextHandler(&logOutput, nil)),
		store: store,
	}
	handler := server.Handler(context.Background())
	routes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v1/internal/operator/users"},
		{http.MethodGet, "/v1/internal/operator/users/target-id"},
		{http.MethodGet, "/v1/internal/operator/users/target-id/activity"},
		{http.MethodPatch, "/v1/internal/operator/users/target-id/plan"},
		{http.MethodPatch, "/v1/internal/operator/users/target-id/status"},
		{http.MethodGet, "/v1/internal/operator/runtime/tasks"},
		{http.MethodGet, "/v1/internal/operator/runtime/events"},
		{http.MethodGet, "/v1/internal/operator/runtime/metrics"},
		{http.MethodGet, "/v1/internal/operator/runtime/health"},
	}

	for i, route := range routes {
		req := signedRequest(t, newAuthSystemForTest(t, secret, time.Minute), route.method, route.path, "", nil, "web", "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", "admin")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s %s status = %d, want 503; body = %s", route.method, route.path, rec.Code, rec.Body.String())
		}
		if store.calls != i+1 {
			t.Fatalf("%s %s authority lookups = %d, want %d", route.method, route.path, store.calls, i+1)
		}
	}
}

func signedRequestForKID(t *testing.T, auth *AuthSystem, kid, method, path string) *http.Request {
	t.Helper()
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s-%d", kid, signedRequestSequence.Add(1)))))[:32]
	secret, ok := auth.keyring[kid]
	if !ok {
		t.Fatalf("missing test key %q", kid)
	}
	sig := hmacSign(t, string(secret), method, path, "", ts, nonce, "web", "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d", "", nil)
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", sig)
	req.Header.Set("X-DA-Key-ID", kid)
	req.Header.Set("X-DA-Channel", "web")
	req.Header.Set("X-DA-Account-ID", "a1b2c3d4-e5f6-4a7b-8c9d-0e1f2a3b4c5d")
	return req
}

func TestHMACAcceptsPreviousKeyDuringOverlap(t *testing.T) {
	auth := &AuthSystem{
		keyring:   map[string][]byte{"active": []byte("0123456789abcdef0123456789abcdef"), "previous": []byte("abcdef0123456789abcdef0123456789")},
		activeKID: "active",
		maxAge:    time.Minute,
		log:       slog.Default(),
		nonces:    newNonceStore(nonceStoreCapacity, time.Minute),
	}
	rec := httptest.NewRecorder()
	auth.InternalHMACAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })).ServeHTTP(rec, signedRequestForKID(t, auth, "previous", http.MethodGet, "/v1/web/auth/me"))
	if rec.Code != http.StatusOK {
		t.Fatalf("previous key status = %d, want 200", rec.Code)
	}
}

func TestHMACRejectsUnknownKey(t *testing.T) {
	auth := &AuthSystem{
		keyring:   map[string][]byte{"active": []byte("0123456789abcdef0123456789abcdef")},
		activeKID: "active",
		maxAge:    time.Minute,
		log:       slog.Default(),
		nonces:    newNonceStore(nonceStoreCapacity, time.Minute),
	}
	unknown := &AuthSystem{keyring: map[string][]byte{"unknown": []byte("abcdef0123456789abcdef0123456789")}, activeKID: "unknown", maxAge: time.Minute, log: slog.Default(), nonces: newNonceStore(nonceStoreCapacity, time.Minute)}
	req := signedRequestForKID(t, unknown, "unknown", http.MethodGet, "/v1/web/auth/me")
	req.Header.Set("X-DA-Key-ID", "unknown")
	rec := httptest.NewRecorder()
	auth.InternalHMACAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("handler must not be called") })).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown key status = %d, want 401", rec.Code)
	}
}

func TestHMACRejectsAtNonceCapacity(t *testing.T) {
	secret := "0123456789abcdef0123456789abcdef"
	auth := &AuthSystem{keyring: map[string][]byte{"active": []byte(secret)}, activeKID: "active", maxAge: time.Minute, log: slog.Default(), nonces: newNonceStore(1, time.Minute)}
	handler := auth.InternalHMACAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	first := signedRequestForKID(t, auth, "active", http.MethodGet, "/v1/web/auth/me")
	second := signedRequestForKID(t, auth, "active", http.MethodGet, "/v1/web/auth/me")
	firstRec := httptest.NewRecorder()
	secondRec := httptest.NewRecorder()
	handler.ServeHTTP(firstRec, first)
	handler.ServeHTTP(secondRec, second)
	if firstRec.Code != http.StatusOK || secondRec.Code != http.StatusUnauthorized {
		t.Fatalf("capacity statuses = %d, %d; want 200, 401", firstRec.Code, secondRec.Code)
	}
}

func TestUnwrapTrustedWebEnvelopeRestoresRequestAndContext(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/v1/web/account/keys", strings.NewReader(`{"request":{"name":"cli"},"context":{"idempotencyKey":"task-1","recentAuth":{"action":"api-key-create","authenticatedAt":1720699200,"sessionVersion":4}}}`))
	if err := unwrapTrustedWebEnvelope(req); err != nil {
		t.Fatalf("unwrapTrustedWebEnvelope: %v", err)
	}
	var body map[string]string
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		t.Fatalf("decode restored request: %v", err)
	}
	if body["name"] != "cli" {
		t.Fatalf("restored body = %#v, want name cli", body)
	}
	trusted, ok := trustedWebContextFromRequest(req.Context())
	if !ok || trusted.IdempotencyKey != "task-1" || trusted.RecentAuth == nil || trusted.RecentAuth.Action != "api-key-create" {
		t.Fatalf("trusted context = %#v, want idempotency and recent auth", trusted)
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
