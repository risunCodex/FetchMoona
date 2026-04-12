package auth

import (
	"testing"
	"time"
)

func TestJWTAuthentication(t *testing.T) {
	secret := []byte("test-secret-key-256-bits-long-enough")
	issuer := "fetchmoona"
	allowedClientIDs := []string{"downaria-web", "downaria-mobile"}
	expiry := 1 * time.Hour
	
	auth := NewJWTAuthenticator(secret, issuer, allowedClientIDs, expiry)
	
	t.Run("create and verify valid token", func(t *testing.T) {
		token, expiresIn, err := auth.CreateToken("downaria-web")
		if err != nil {
			t.Fatalf("failed to create token: %v", err)
		}
		
		if token == "" {
			t.Error("token should not be empty")
		}
		
		if expiresIn != 3600 {
			t.Errorf("expected expires_in 3600, got %d", expiresIn)
		}
		
		claims, err := auth.Verify(token)
		if err != nil {
			t.Errorf("failed to verify token: %v", err)
		}
		
		if claims.Issuer != issuer {
			t.Errorf("expected issuer %s, got %s", issuer, claims.Issuer)
		}
		
		if len(claims.Audience) == 0 || claims.Audience[0] != "downaria-web" {
			t.Errorf("expected audience downaria-web, got %v", claims.Audience)
		}
	})
	
	t.Run("invalid client ID", func(t *testing.T) {
		_, _, err := auth.CreateToken("invalid-client")
		if err != ErrInvalidClientID {
			t.Errorf("expected ErrInvalidClientID, got %v", err)
		}
	})
	
	t.Run("expired token", func(t *testing.T) {
		shortAuth := NewJWTAuthenticator(secret, issuer, allowedClientIDs, 1*time.Millisecond)
		token, _, err := shortAuth.CreateToken("downaria-web")
		if err != nil {
			t.Fatalf("failed to create token: %v", err)
		}
		
		time.Sleep(10 * time.Millisecond)
		
		_, err = auth.Verify(token)
		if err != ErrInvalidToken {
			t.Errorf("expected ErrInvalidToken for expired token, got %v", err)
		}
	})
	
	t.Run("invalid signature", func(t *testing.T) {
		wrongSecret := []byte("wrong-secret-key")
		wrongAuth := NewJWTAuthenticator(wrongSecret, issuer, allowedClientIDs, expiry)
		token, _, _ := wrongAuth.CreateToken("downaria-web")
		
		_, err := auth.Verify(token)
		if err != ErrInvalidToken {
			t.Errorf("expected ErrInvalidToken for wrong signature, got %v", err)
		}
	})
	
	t.Run("wrong issuer", func(t *testing.T) {
		wrongIssuerAuth := NewJWTAuthenticator(secret, "wrong-issuer", allowedClientIDs, expiry)
		token, _, _ := wrongIssuerAuth.CreateToken("downaria-web")
		
		_, err := auth.Verify(token)
		if err != ErrInvalidIssuer {
			t.Errorf("expected ErrInvalidIssuer, got %v", err)
		}
	})
	
	t.Run("wrong audience", func(t *testing.T) {
		otherAuth := NewJWTAuthenticator(secret, issuer, []string{"other-client"}, expiry)
		token, _, _ := otherAuth.CreateToken("other-client")
		
		_, err := auth.Verify(token)
		if err != ErrInvalidAudience {
			t.Errorf("expected ErrInvalidAudience, got %v", err)
		}
	})
}
