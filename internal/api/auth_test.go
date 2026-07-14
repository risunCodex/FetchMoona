package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"fetchmoona/internal/config"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testHMACSecret = "test-hmac-secret-456"

func newTestAuth(t *testing.T) *AuthSystem {
	t.Helper()
	return newTestAuthWithConfig(t, config.Config{
		HMACSecret: testHMACSecret,
		HMACMaxAge: 5 * time.Minute,
	})
}

func newTestAuthWithConfig(t *testing.T, cfg config.Config) *AuthSystem {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return NewAuthSystem(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func testNonce(n int) string { return fmt.Sprintf("%032x", n) }

func signedInternalRequest(t *testing.T, method, target, timestamp, nonce, body string) *http.Request {
	t.Helper()
	return signedInternalRequestWithAccount(t, method, target, timestamp, nonce, body, "")
}

func signedInternalRequestWithAccount(t *testing.T, method, target, timestamp, nonce, body, accountID string) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	query, err := canonicalQueryFromRaw(req.URL.RawQuery)
	require.NoError(t, err)

	canonical := CanonicalRequestV2(method, req.URL.EscapedPath(), query, timestamp, nonce, "web", accountID, []byte(body))
	req.Header.Set("X-DA-Channel", "web")
	if accountID != "" {
		req.Header.Set("X-DA-Account-ID", accountID)
	}

	mac := hmac.New(sha256.New, []byte(testHMACSecret))
	_, err = mac.Write([]byte(canonical))
	require.NoError(t, err)
	req.Header.Set("X-Timestamp", timestamp)
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", hex.EncodeToString(mac.Sum(nil)))
	return req
}

func protectedHandler(auth *AuthSystem, handler http.HandlerFunc) http.Handler {
	return auth.InternalHMACAuth()(handler)
}

func TestCanonicalQuery(t *testing.T) {
	values := url.Values{
		"z":        {"last"},
		"a":        {"two", "one"},
		"flag":     {""},
		"sp ace":   {"hello world"},
		"reserved": {"!*'()"},
	}
	assert.Equal(t, "a=one&a=two&flag=&reserved=%21%2A%27%28%29&sp%20ace=hello%20world&z=last", CanonicalQuery(values))
	assert.Equal(t, "", CanonicalQuery(url.Values{}))
}

func TestCanonicalRequest(t *testing.T) {
	body := []byte("raw\nbody")
	bodyHash := sha256.Sum256(body)
	wantV2 := "DOWNARIA-HMAC-V2\nPOST\n/api/v1/web/download/item%2Fpart\na=1&flag=\n1720699200\n0123456789abcdef0123456789abcdef\nweb\n8d3e5f4a-1b2c-4d6e-8f90-a1b2c3d4e5f6\n\n" + hex.EncodeToString(bodyHash[:])
	assert.Equal(t, wantV2, CanonicalRequestV2("post", "/api/v1/web/download/item%2Fpart", "a=1&flag=", "1720699200", "0123456789abcdef0123456789abcdef", "web", "8d3e5f4a-1b2c-4d6e-8f90-a1b2c3d4e5f6", body))

	wantV2Guest := "DOWNARIA-HMAC-V2\nPOST\n/api/v1/web/download/item%2Fpart\na=1&flag=\n1720699200\n0123456789abcdef0123456789abcdef\nweb\n\n\n" + hex.EncodeToString(bodyHash[:])
	assert.Equal(t, wantV2Guest, CanonicalRequestV2("post", "/api/v1/web/download/item%2Fpart", "a=1&flag=", "1720699200", "0123456789abcdef0123456789abcdef", "web", "", body))

	// Operator V2 includes operatorRole after accountID.
	wantV2Op := "DOWNARIA-HMAC-V2\nPOST\n/api/v1/internal/operator/runtime/tasks\na=1&flag=\n1720699200\n0123456789abcdef0123456789abcdef\nweb\n8d3e5f4a-1b2c-4d6e-8f90-a1b2c3d4e5f6\nadmin\n" + hex.EncodeToString(bodyHash[:])
	assert.Equal(t, wantV2Op, CanonicalRequestV2Operator("post", "/api/v1/internal/operator/runtime/tasks", "a=1&flag=", "1720699200", "0123456789abcdef0123456789abcdef", "web", "8d3e5f4a-1b2c-4d6e-8f90-a1b2c3d4e5f6", "admin", body))
}

func TestInternalHMACAuth_ValidCanonicalRequestRestoresBody(t *testing.T) {
	auth := newTestAuth(t)
	body := `{"url":"https://example.com/video"}`
	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	req := signedInternalRequest(t, http.MethodPost, "/api/v1/web/extract?tag=two&tag=one&flag", timestamp, testNonce(1), body)

	handler := protectedHandler(auth, func(w http.ResponseWriter, r *http.Request) {
		restored, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		assert.Equal(t, body, string(restored))
		assert.Equal(t, "web", InternalChannelFromContext(r.Context()))
		assert.Empty(t, InternalAccountIDFromContext(r.Context()))
		w.WriteHeader(http.StatusNoContent)
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNoContent, rec.Code)
}

func TestInternalHMACAuth_WebRequiresV2Attribution(t *testing.T) {
	auth := newTestAuth(t)
	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	handler := protectedHandler(auth, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })

	guest := signedInternalRequest(t, http.MethodGet, "/api/v1/web/download/task", timestamp, testNonce(4), "")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, guest)
	assert.Equal(t, http.StatusNoContent, rec.Code)

	for i, test := range []struct {
		name   string
		mutate func(*http.Request)
	}{
		{name: "missing channel", mutate: func(req *http.Request) { req.Header.Del("X-DA-Channel") }},
		{name: "wrong channel", mutate: func(req *http.Request) { req.Header.Set("X-DA-Channel", "api") }},
		{name: "duplicate channel", mutate: func(req *http.Request) { req.Header.Add("X-DA-Channel", "web") }},
		{name: "invalid account", mutate: func(req *http.Request) { req.Header.Set("X-DA-Account-ID", "not-a-uuid") }},
		{name: "modified valid account", mutate: func(req *http.Request) { req.Header.Set("X-DA-Account-ID", "8d3e5f4a-1b2c-4d6e-8f90-a1b2c3d4e5f6") }},
		{name: "duplicate account", mutate: func(req *http.Request) { req.Header.Add("X-DA-Account-ID", "8d3e5f4a-1b2c-4d6e-8f90-a1b2c3d4e5f6") }},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := signedInternalRequest(t, http.MethodGet, "/api/v1/web/download/task", timestamp, testNonce(5+i), "")
			if test.name == "modified valid account" {
				req = signedInternalRequestWithAccount(t, http.MethodGet, "/api/v1/web/download/task", timestamp, testNonce(5+i), "", "0d3e5f4a-1b2c-4d6e-8f90-a1b2c3d4e5f6")
			}
			test.mutate(req)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusUnauthorized, rec.Code)
		})
	}
}

func TestInternalHMACAuth_WebNormalizesOptionalAccountUUID(t *testing.T) {
	auth := newTestAuth(t)
	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	canonicalAccountID := "8d3e5f4a-1b2c-4d6e-8f90-a1b2c3d4e5f6"
	req := signedInternalRequestWithAccount(t, http.MethodGet, "/api/v1/web/download/task", timestamp, testNonce(20), "", canonicalAccountID)
	req.Header.Set("X-DA-Account-ID", strings.ToUpper(canonicalAccountID))
	rec := httptest.NewRecorder()
	protectedHandler(auth, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "web", InternalChannelFromContext(r.Context()))
		assert.Equal(t, canonicalAccountID, InternalAccountIDFromContext(r.Context()))
		w.WriteHeader(http.StatusNoContent)
	}).ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNoContent, rec.Code)
}

func TestInternalHMACAuth_BindsAllCanonicalComponents(t *testing.T) {
	body := `{"url":"https://example.com/video"}`
	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	cases := []struct {
		name   string
		mutate func(*http.Request)
	}{
		{name: "method", mutate: func(req *http.Request) { req.Method = http.MethodGet }},
		{name: "path", mutate: func(req *http.Request) { req.URL.Path = "/api/v1/web/convert" }},
		{name: "query", mutate: func(req *http.Request) { req.URL.RawQuery = "tag=one&tag=three&flag" }},
		{name: "body", mutate: func(req *http.Request) {
			req.Body = io.NopCloser(strings.NewReader(`{"url":"https://example.com/other"}`))
		}},
		{name: "timestamp", mutate: func(req *http.Request) {
			ts, err := strconv.ParseInt(req.Header.Get("X-Timestamp"), 10, 64)
			require.NoError(t, err)
			req.Header.Set("X-Timestamp", strconv.FormatInt(ts+1, 10))
		}},
		{name: "nonce", mutate: func(req *http.Request) { req.Header.Set("X-Nonce", testNonce(99)) }},
	}
	for i, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			auth := newTestAuth(t)
			req := signedInternalRequest(t, http.MethodPost, "/api/v1/web/extract?tag=two&tag=one&flag", timestamp, testNonce(i+10), body)
			test.mutate(req)
			rec := httptest.NewRecorder()
			protectedHandler(auth, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }).ServeHTTP(rec, req)
			assert.Equal(t, http.StatusUnauthorized, rec.Code)
		})
	}
}

func TestInternalHMACAuth_FileQueryIsSigned(t *testing.T) {
	auth := newTestAuth(t)
	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	target := "/api/v1/web/download/task-1/file?expires=1720699500&signature=anti-hotlink&tag=a%20b"
	valid := signedInternalRequest(t, http.MethodGet, target, timestamp, testNonce(30), "")
	handler := protectedHandler(auth, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, valid)
	assert.Equal(t, http.StatusNoContent, rec.Code)

	mismatched := signedInternalRequest(t, http.MethodGet, target, timestamp, testNonce(31), "")
	mismatched.URL.RawQuery = "expires=1720699501&signature=anti-hotlink&tag=a%20b"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, mismatched)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestInternalHMACAuth_RejectsMissingAndMalformedHeaders(t *testing.T) {
	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	for _, test := range []struct {
		name   string
		mutate func(*http.Request)
	}{
		{name: "missing timestamp", mutate: func(req *http.Request) { req.Header.Del("X-Timestamp") }},
		{name: "missing nonce", mutate: func(req *http.Request) { req.Header.Del("X-Nonce") }},
		{name: "missing signature", mutate: func(req *http.Request) { req.Header.Del("X-Signature") }},
		{name: "malformed nonce", mutate: func(req *http.Request) { req.Header.Set("X-Nonce", strings.Repeat("A", 32)) }},
		{name: "malformed signature", mutate: func(req *http.Request) { req.Header.Set("X-Signature", "not-hex") }},
		{name: "duplicate signature", mutate: func(req *http.Request) { req.Header.Add("X-Signature", strings.Repeat("0", 64)) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			auth := newTestAuth(t)
			req := signedInternalRequest(t, http.MethodGet, "/api/v1/web/download/task", timestamp, testNonce(40), "")
			test.mutate(req)
			rec := httptest.NewRecorder()
			protectedHandler(auth, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }).ServeHTTP(rec, req)
			assert.Equal(t, http.StatusUnauthorized, rec.Code)
			assert.Contains(t, rec.Body.String(), `"message":"unauthorized"`)
		})
	}
}

func TestInternalHMACAuth_RejectsExpiredAndFutureTimestamps(t *testing.T) {
	for i, timestamp := range []string{
		fmt.Sprintf("%d", time.Now().Add(-6*time.Minute).Unix()),
		fmt.Sprintf("%d", time.Now().Add(6*time.Minute).Unix()),
		"not-a-timestamp",
	} {
		t.Run(timestamp, func(t *testing.T) {
			auth := newTestAuth(t)
			req := signedInternalRequest(t, http.MethodGet, "/api/v1/web/download/task", timestamp, testNonce(50+i), "")
			rec := httptest.NewRecorder()
			protectedHandler(auth, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }).ServeHTTP(rec, req)
			assert.Equal(t, http.StatusUnauthorized, rec.Code)
		})
	}
}

func TestInternalHMACAuth_InvalidSignatureDoesNotConsumeNonce(t *testing.T) {
	auth := newTestAuth(t)
	timestamp := fmt.Sprintf("%d", time.Now().Unix())
	nonce := testNonce(60)
	handler := protectedHandler(auth, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })

	invalid := signedInternalRequest(t, http.MethodGet, "/api/v1/web/download/task", timestamp, nonce, "")
	invalid.Header.Set("X-Signature", strings.Repeat("0", 64))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, invalid)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	valid := signedInternalRequest(t, http.MethodGet, "/api/v1/web/download/task", timestamp, nonce, "")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, valid)
	assert.Equal(t, http.StatusNoContent, rec.Code)

	replay := signedInternalRequest(t, http.MethodGet, "/api/v1/web/download/task", timestamp, nonce, "")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, replay)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestNonceStore_FailsClosedAtCapacity(t *testing.T) {
	store := newNonceStore(2, time.Hour)
	assert.True(t, store.consume(testNonce(70)))
	assert.True(t, store.consume(testNonce(71)))
	assert.False(t, store.consume(testNonce(72)))
}

func TestInternalHMACAuth_FailsClosedWithoutSecret(t *testing.T) {
	auth := newTestAuthWithConfig(t, config.Config{HMACMaxAge: time.Minute})
	req := signedInternalRequest(t, http.MethodGet, "/api/v1/web/download/task", fmt.Sprintf("%d", time.Now().Unix()), testNonce(80), "")
	rec := httptest.NewRecorder()
	protectedHandler(auth, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }).ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}
