package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestHMACAuthentication(t *testing.T) {
	keys := []APIKey{
		{Key: "test-key", Secret: "test-secret", Name: "Test"},
	}
	keyStore := NewMemoryKeyStore(keys)
	nonceStore := NewMemoryNonceStore(context.Background(), 5*time.Minute)
	auth := NewHMACAuthenticator(keyStore, nonceStore, 5*time.Minute)

	t.Run("valid signature", func(t *testing.T) {
		body := []byte(`{"url":"https://example.com"}`)
		timestamp := strconv.FormatInt(time.Now().Unix(), 10)
		nonce := "test-nonce-1"

		bodyHash := sha256.Sum256(body)
		canonical := fmt.Sprintf("POST\n/api/v1/extract\n%s\n%s\n%x", timestamp, nonce, bodyHash)
		mac := hmac.New(sha256.New, []byte("test-secret"))
		mac.Write([]byte(canonical))
		signature := hex.EncodeToString(mac.Sum(nil))

		req, _ := http.NewRequest("POST", "/api/v1/extract", bytes.NewReader(body))
		req.Header.Set("X-API-Key", "test-key")
		req.Header.Set("X-Timestamp", timestamp)
		req.Header.Set("X-Nonce", nonce)
		req.Header.Set("X-Signature", signature)

		if err := auth.Verify(req); err != nil {
			t.Errorf("expected no error, got %v", err)
		}
	})

	t.Run("expired timestamp", func(t *testing.T) {
		body := []byte(`{"url":"https://example.com"}`)
		timestamp := strconv.FormatInt(time.Now().Add(-10*time.Minute).Unix(), 10)
		nonce := "test-nonce-2"

		bodyHash := sha256.Sum256(body)
		canonical := fmt.Sprintf("POST\n/api/v1/extract\n%s\n%s\n%x", timestamp, nonce, bodyHash)
		mac := hmac.New(sha256.New, []byte("test-secret"))
		mac.Write([]byte(canonical))
		signature := hex.EncodeToString(mac.Sum(nil))

		req, _ := http.NewRequest("POST", "/api/v1/extract", bytes.NewReader(body))
		req.Header.Set("X-API-Key", "test-key")
		req.Header.Set("X-Timestamp", timestamp)
		req.Header.Set("X-Nonce", nonce)
		req.Header.Set("X-Signature", signature)

		err := auth.Verify(req)
		if err != ErrTimestampExpired {
			t.Errorf("expected ErrTimestampExpired, got %v", err)
		}
	})

	t.Run("future timestamp", func(t *testing.T) {
		body := []byte(`{"url":"https://example.com"}`)
		timestamp := strconv.FormatInt(time.Now().Add(10*time.Minute).Unix(), 10)
		nonce := "test-nonce-future"

		bodyHash := sha256.Sum256(body)
		canonical := fmt.Sprintf("POST\n/api/v1/extract\n%s\n%s\n%x", timestamp, nonce, bodyHash)
		mac := hmac.New(sha256.New, []byte("test-secret"))
		mac.Write([]byte(canonical))
		signature := hex.EncodeToString(mac.Sum(nil))

		req, _ := http.NewRequest("POST", "/api/v1/extract", bytes.NewReader(body))
		req.Header.Set("X-API-Key", "test-key")
		req.Header.Set("X-Timestamp", timestamp)
		req.Header.Set("X-Nonce", nonce)
		req.Header.Set("X-Signature", signature)

		err := auth.Verify(req)
		if err != ErrTimestampInFuture {
			t.Errorf("expected ErrTimestampInFuture, got %v", err)
		}
	})

	t.Run("reused nonce", func(t *testing.T) {
		body := []byte(`{"url":"https://example.com"}`)
		timestamp := strconv.FormatInt(time.Now().Unix(), 10)
		nonce := "test-nonce-3"

		bodyHash := sha256.Sum256(body)
		canonical := fmt.Sprintf("POST\n/api/v1/extract\n%s\n%s\n%x", timestamp, nonce, bodyHash)
		mac := hmac.New(sha256.New, []byte("test-secret"))
		mac.Write([]byte(canonical))
		signature := hex.EncodeToString(mac.Sum(nil))

		req1, _ := http.NewRequest("POST", "/api/v1/extract", bytes.NewReader(body))
		req1.Header.Set("X-API-Key", "test-key")
		req1.Header.Set("X-Timestamp", timestamp)
		req1.Header.Set("X-Nonce", nonce)
		req1.Header.Set("X-Signature", signature)

		if err := auth.Verify(req1); err != nil {
			t.Errorf("first request should succeed, got %v", err)
		}

		req2, _ := http.NewRequest("POST", "/api/v1/extract", bytes.NewReader(body))
		req2.Header.Set("X-API-Key", "test-key")
		req2.Header.Set("X-Timestamp", timestamp)
		req2.Header.Set("X-Nonce", nonce)
		req2.Header.Set("X-Signature", signature)

		err := auth.Verify(req2)
		if err != ErrNonceReused {
			t.Errorf("expected ErrNonceReused, got %v", err)
		}
	})

	t.Run("invalid signature", func(t *testing.T) {
		body := []byte(`{"url":"https://example.com"}`)
		timestamp := strconv.FormatInt(time.Now().Unix(), 10)
		nonce := "test-nonce-4"

		req, _ := http.NewRequest("POST", "/api/v1/extract", bytes.NewReader(body))
		req.Header.Set("X-API-Key", "test-key")
		req.Header.Set("X-Timestamp", timestamp)
		req.Header.Set("X-Nonce", nonce)
		req.Header.Set("X-Signature", "invalid-signature")

		err := auth.Verify(req)
		if err != ErrInvalidSignature {
			t.Errorf("expected ErrInvalidSignature, got %v", err)
		}
	})

	t.Run("invalid API key", func(t *testing.T) {
		body := []byte(`{"url":"https://example.com"}`)
		timestamp := strconv.FormatInt(time.Now().Unix(), 10)
		nonce := "test-nonce-5"

		req, _ := http.NewRequest("POST", "/api/v1/extract", bytes.NewReader(body))
		req.Header.Set("X-API-Key", "invalid-key")
		req.Header.Set("X-Timestamp", timestamp)
		req.Header.Set("X-Nonce", nonce)
		req.Header.Set("X-Signature", "some-signature")

		err := auth.Verify(req)
		if err != ErrInvalidAPIKey {
			t.Errorf("expected ErrInvalidAPIKey, got %v", err)
		}
	})
}

func TestNewMemoryNonceStoreHandlesNonPositiveTTL(t *testing.T) {
	store := NewMemoryNonceStore(context.Background(), 0)
	if store == nil {
		t.Fatal("expected store")
	}
	if !store.Use("nonce") {
		t.Fatal("expected first nonce use to succeed")
	}
}
