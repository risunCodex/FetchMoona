package middleware

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRequireWebTrustRejectsQueryTampering(t *testing.T) {
	secret := "test-shared-secret"
	handler := RequireWebTrust(WebTrustConfig{SharedSecret: secret, MaxAge: time.Minute})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := "nonce-query-tamper"
	validPath := "/api/v1/web/proxy?url=https%3A%2F%2Fcdn.example.com%2Fa.mp4"
	signature := buildWebTrustSignature(secret, http.MethodGet, validPath, timestamp, nonce, "")

	validReq := httptest.NewRequest(http.MethodGet, validPath, nil)
	validReq.Header.Set("X-DA-Timestamp", timestamp)
	validReq.Header.Set("X-DA-Nonce", nonce)
	validReq.Header.Set("X-DA-Signature", signature)
	validRec := httptest.NewRecorder()
	handler.ServeHTTP(validRec, validReq)
	if validRec.Code != http.StatusOK {
		t.Fatalf("valid status = %d, want %d", validRec.Code, http.StatusOK)
	}

	tamperedReq := httptest.NewRequest(http.MethodGet, "/api/v1/web/proxy?url=https%3A%2F%2Fevil.example.com%2Fx.mp4", nil)
	tamperedReq.Header = validReq.Header.Clone()
	tamperedRec := httptest.NewRecorder()
	handler.ServeHTTP(tamperedRec, tamperedReq)
	if tamperedRec.Code != http.StatusUnauthorized {
		t.Fatalf("tampered status = %d, want %d", tamperedRec.Code, http.StatusUnauthorized)
	}
	if code := authErrorCodeFromBody(t, tamperedRec.Body.Bytes()); code != "auth_invalid_signature" {
		t.Fatalf("error code = %q, want %q", code, "auth_invalid_signature")
	}
}

func TestRequireWebTrustRejectsReplayNonce(t *testing.T) {
	secret := "test-shared-secret"
	handler := RequireWebTrust(WebTrustConfig{SharedSecret: secret, MaxAge: time.Minute})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := "nonce-replay"
	body := `{"url":"https://example.com/video"}`
	path := "/api/v1/web/download"
	signature := buildWebTrustSignature(secret, http.MethodPost, path, timestamp, nonce, body)

	firstReq := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	firstReq.Header.Set("X-DA-Timestamp", timestamp)
	firstReq.Header.Set("X-DA-Nonce", nonce)
	firstReq.Header.Set("X-DA-Signature", signature)
	firstRec := httptest.NewRecorder()
	handler.ServeHTTP(firstRec, firstReq)
	if firstRec.Code != http.StatusOK {
		t.Fatalf("first status = %d, want %d", firstRec.Code, http.StatusOK)
	}

	secondReq := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	secondReq.Header = firstReq.Header.Clone()
	secondRec := httptest.NewRecorder()
	handler.ServeHTTP(secondRec, secondReq)
	if secondRec.Code != http.StatusUnauthorized {
		t.Fatalf("second status = %d, want %d", secondRec.Code, http.StatusUnauthorized)
	}
	if code := authErrorCodeFromBody(t, secondRec.Body.Bytes()); code != "auth_replayed_nonce" {
		t.Fatalf("error code = %q, want %q", code, "auth_replayed_nonce")
	}
}

func buildWebTrustSignature(secret, method, path, timestamp, nonce, body string) string {
	payload := method + "\n" + path + "\n" + timestamp + "\n" + nonce + "\n" + body
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

func authErrorCodeFromBody(t *testing.T, body []byte) string {
	t.Helper()
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("failed to parse auth error body: %v (body=%q)", err, string(body))
	}
	return payload.Error.Code
}
