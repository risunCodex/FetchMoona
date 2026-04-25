package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Errors
var (
	ErrMissingAuthHeaders = errors.New("missing authentication headers")
	ErrMissingAPIKey      = errors.New("missing API key")
	ErrInvalidAPIKey      = errors.New("invalid API key")
	ErrInvalidTimestamp   = errors.New("invalid timestamp format")
	ErrTimestampExpired   = errors.New("timestamp expired")
	ErrTimestampInFuture  = errors.New("timestamp too far in future")
	ErrNonceReused        = errors.New("nonce already used")
	ErrInvalidSignature   = errors.New("invalid signature")
	ErrMissingToken       = errors.New("missing token")
	ErrInvalidToken       = errors.New("invalid token")
	ErrInvalidIssuer      = errors.New("invalid issuer")
	ErrInvalidAudience    = errors.New("invalid audience")
	ErrInvalidSubject     = errors.New("invalid subject")
	ErrInvalidClientID    = errors.New("invalid client ID")
)

// APIKey represents an API key with its secret
type APIKey struct {
	Key    string `json:"key"`
	Secret string `json:"secret"`
	Name   string `json:"name"`
}

// KeyStore manages API keys
type KeyStore interface {
	GetSecret(apiKey string) (string, error)
}

// MemoryKeyStore stores API keys in memory
type MemoryKeyStore struct {
	mu      sync.RWMutex
	secrets map[string]string
}

func NewMemoryKeyStore(keys []APIKey) *MemoryKeyStore {
	secrets := make(map[string]string)
	for _, k := range keys {
		secrets[k.Key] = k.Secret
	}
	return &MemoryKeyStore{secrets: secrets}
}

func (s *MemoryKeyStore) GetSecret(apiKey string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	secret, ok := s.secrets[apiKey]
	if !ok {
		return "", ErrInvalidAPIKey
	}
	return secret, nil
}

// NonceStore prevents replay attacks
type NonceStore interface {
	Use(nonce string) bool
}

// MemoryNonceStore stores nonces in memory with TTL
type MemoryNonceStore struct {
	mu     sync.Mutex
	nonces map[string]time.Time
	ttl    time.Duration
}

func NewMemoryNonceStore(ctx context.Context, ttl time.Duration) *MemoryNonceStore {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	store := &MemoryNonceStore{
		nonces: make(map[string]time.Time),
		ttl:    ttl,
	}
	go store.cleanup(ctx)
	return store
}

func (s *MemoryNonceStore) Use(nonce string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.nonces[nonce]; exists {
		return false
	}

	s.nonces[nonce] = time.Now()
	return true
}

func (s *MemoryNonceStore) cleanup(ctx context.Context) {
	ticker := time.NewTicker(s.ttl)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.mu.Lock()
			cutoff := time.Now().Add(-s.ttl)
			for nonce, usedAt := range s.nonces {
				if usedAt.Before(cutoff) {
					delete(s.nonces, nonce)
				}
			}
			s.mu.Unlock()
		}
	}
}

// HMACAuthenticator validates HMAC-SHA256 signatures
type HMACAuthenticator struct {
	keyStore   KeyStore
	nonceStore NonceStore
	maxAge     time.Duration
}

func NewHMACAuthenticator(ks KeyStore, ns NonceStore, maxAge time.Duration) *HMACAuthenticator {
	return &HMACAuthenticator{
		keyStore:   ks,
		nonceStore: ns,
		maxAge:     maxAge,
	}
}

func (a *HMACAuthenticator) Verify(r *http.Request) error {
	apiKey := r.Header.Get("X-API-Key")
	timestamp := r.Header.Get("X-Timestamp")
	nonce := r.Header.Get("X-Nonce")
	signature := r.Header.Get("X-Signature")

	if apiKey == "" || timestamp == "" || nonce == "" || signature == "" {
		return ErrMissingAuthHeaders
	}

	secret, err := a.keyStore.GetSecret(apiKey)
	if err != nil {
		return err
	}

	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return ErrInvalidTimestamp
	}

	now := time.Now()
	issuedAt := time.Unix(ts, 0)
	if issuedAt.Before(now.Add(-a.maxAge)) {
		return ErrTimestampExpired
	}
	if issuedAt.After(now.Add(a.maxAge)) {
		return ErrTimestampInFuture
	}

	if !a.nonceStore.Use(nonce) {
		return ErrNonceReused
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))

	expected := a.computeSignature(r.Method, r.URL.Path, timestamp, nonce, body, secret)
	if !hmac.Equal([]byte(signature), []byte(expected)) {
		return ErrInvalidSignature
	}

	return nil
}

func (a *HMACAuthenticator) computeSignature(method, path, timestamp, nonce string, body []byte, secret string) string {
	bodyHash := sha256.Sum256(body)
	canonical := fmt.Sprintf("%s\n%s\n%s\n%s\n%x", method, path, timestamp, nonce, bodyHash)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

// JWTAuthenticator manages JWT tokens
type JWTAuthenticator struct {
	secret      []byte
	issuer      string
	allowedAuds map[string]bool
	expiry      time.Duration
}

func NewJWTAuthenticator(secret []byte, issuer string, allowedClientIDs []string, expiry time.Duration) *JWTAuthenticator {
	auds := make(map[string]bool)
	for _, id := range allowedClientIDs {
		auds[id] = true
	}
	return &JWTAuthenticator{
		secret:      secret,
		issuer:      issuer,
		allowedAuds: auds,
		expiry:      expiry,
	}
}

func (a *JWTAuthenticator) CreateToken(clientID string) (string, int64, error) {
	if !a.allowedAuds[clientID] {
		return "", 0, ErrInvalidClientID
	}

	now := time.Now()
	exp := now.Add(a.expiry)

	claims := jwt.RegisteredClaims{
		Issuer:    a.issuer,
		Audience:  jwt.ClaimStrings{clientID},
		Subject:   "web-session",
		ExpiresAt: jwt.NewNumericDate(exp),
		IssuedAt:  jwt.NewNumericDate(now),
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString(a.secret)
	if err != nil {
		return "", 0, err
	}

	return signed, int64(a.expiry.Seconds()), nil
}

func (a *JWTAuthenticator) Verify(tokenString string) (*jwt.RegisteredClaims, error) {
	token, err := jwt.ParseWithClaims(tokenString, &jwt.RegisteredClaims{}, func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return a.secret, nil
	})

	if err != nil {
		return nil, ErrInvalidToken
	}

	if !token.Valid {
		return nil, ErrInvalidToken
	}

	claims, ok := token.Claims.(*jwt.RegisteredClaims)
	if !ok {
		return nil, ErrInvalidToken
	}

	if claims.Issuer != a.issuer {
		return nil, ErrInvalidIssuer
	}

	if len(claims.Audience) == 0 || !a.allowedAuds[claims.Audience[0]] {
		return nil, ErrInvalidAudience
	}
	if claims.Subject != "web-session" {
		return nil, ErrInvalidSubject
	}

	return claims, nil
}
