package auth

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestHMACVerifyAndRejectReplay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := NewHMACAuthenticator(NewMemoryKeyStore([]APIKey{{Key: "key", Secret: "secret"}}), NewMemoryNonceStore(ctx, time.Minute), time.Minute)
	body := []byte(`{"ok":true}`)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := "n1"
	sig := a.computeSignature(http.MethodPost, "/api/v1/extract", ts, nonce, body, "secret")
	req, _ := http.NewRequest(http.MethodPost, "/api/v1/extract", bytes.NewReader(body))
	req.Header.Set("X-API-Key", "key")
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Nonce", nonce)
	req.Header.Set("X-Signature", sig)
	if err := a.Verify(req); err != nil {
		t.Fatal(err)
	}
	req.Body = ioNopCloser(body)
	if err := a.Verify(req); !errors.Is(err, ErrNonceReused) {
		t.Fatalf("expected replay error, got %v", err)
	}
}

func TestJWTCreateAndVerify(t *testing.T) {
	a := NewJWTAuthenticator([]byte("secret"), "fetchmoona", []string{"web"}, time.Minute)
	token, ttl, err := a.CreateToken("web")
	if err != nil || ttl <= 0 {
		t.Fatalf("create token: %v ttl=%d", err, ttl)
	}
	claims, err := a.Verify(token)
	if err != nil {
		t.Fatal(err)
	}
	if claims.Issuer != "fetchmoona" || claims.Subject != "web-session" {
		t.Fatalf("claims = %#v", claims)
	}
	if _, _, err := a.CreateToken("unknown"); !errors.Is(err, ErrInvalidClientID) {
		t.Fatalf("expected invalid client, got %v", err)
	}
}

type readCloser struct{ *bytes.Reader }

func (readCloser) Close() error { return nil }

func ioNopCloser(b []byte) readCloser { return readCloser{bytes.NewReader(b)} }
