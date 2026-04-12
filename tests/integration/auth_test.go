package integration

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"fetchmoona/internal/auth"
)

func TestAPIKeyAuthFlow(t *testing.T) {
	// Setup
	apiKeys := []auth.APIKey{
		{Key: "test-key", Secret: "test-secret", Name: "Test"},
	}
	keyStore := auth.NewMemoryKeyStore(apiKeys)

	// Mock router (simplified)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/extract", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"data":    map[string]string{"platform": "twitter"},
		})
	})

	handler := auth.APIKeyMiddleware(keyStore)(mux)
	server := httptest.NewServer(handler)
	defer server.Close()

	// Test valid API key request
	body := []byte(`{"url":"https://twitter.com/user/status/123"}`)

	req, _ := http.NewRequest("POST", server.URL+"/api/v1/extract", bytes.NewReader(body))
	req.Header.Set("X-API-Key", "test-key")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected status 200, got %d", resp.StatusCode)
	}

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)

	if !result["success"].(bool) {
		t.Error("expected success=true")
	}

	// Missing API key should fail
	reqMissing, _ := http.NewRequest("POST", server.URL+"/api/v1/extract", bytes.NewReader(body))
	respMissing, err := http.DefaultClient.Do(reqMissing)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer respMissing.Body.Close()
	if respMissing.StatusCode != http.StatusUnauthorized {
		t.Errorf("expected status 401, got %d", respMissing.StatusCode)
	}
}

func TestJWTAuthFlow(t *testing.T) {
	// Setup
	secret := []byte("test-secret-key-256-bits-long")
	issuer := "fetchmoona"
	allowedClientIDs := []string{"downaria-web"}
	expiry := 1 * time.Hour

	jwtAuth := auth.NewJWTAuthenticator(secret, issuer, allowedClientIDs, expiry)

	// Mock router
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/web/session", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ClientID string `json:"client_id"`
		}
		json.NewDecoder(r.Body).Decode(&body)

		token, expiresIn, err := jwtAuth.CreateToken(body.ClientID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"data": map[string]interface{}{
				"token":      token,
				"expires_in": expiresIn,
			},
		})
	})

	mux.HandleFunc("POST /api/web/extract", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"data":    map[string]string{"platform": "twitter"},
		})
	})

	server := httptest.NewServer(mux)
	defer server.Close()

	// Step 1: Create session
	sessionReq, _ := http.NewRequest("POST", server.URL+"/api/web/session",
		bytes.NewReader([]byte(`{"client_id":"downaria-web"}`)))
	sessionReq.Header.Set("Content-Type", "application/json")

	sessionResp, err := http.DefaultClient.Do(sessionReq)
	if err != nil {
		t.Fatalf("session request failed: %v", err)
	}
	defer sessionResp.Body.Close()

	if sessionResp.StatusCode != http.StatusOK {
		t.Errorf("expected status 200, got %d", sessionResp.StatusCode)
	}

	var sessionResult struct {
		Success bool `json:"success"`
		Data    struct {
			Token     string `json:"token"`
			ExpiresIn int64  `json:"expires_in"`
		} `json:"data"`
	}
	json.NewDecoder(sessionResp.Body).Decode(&sessionResult)

	if !sessionResult.Success {
		t.Fatal("session creation failed")
	}

	token := sessionResult.Data.Token
	if token == "" {
		t.Fatal("token is empty")
	}

	// Step 2: Use token for authenticated request
	handler := auth.JWTMiddleware(jwtAuth)(mux)
	authServer := httptest.NewServer(handler)
	defer authServer.Close()

	extractReq, _ := http.NewRequest("POST", authServer.URL+"/api/web/extract",
		bytes.NewReader([]byte(`{"url":"https://twitter.com/user/status/123"}`)))
	extractReq.Header.Set("Content-Type", "application/json")
	extractReq.Header.Set("Authorization", "Bearer "+token)

	extractResp, err := http.DefaultClient.Do(extractReq)
	if err != nil {
		t.Fatalf("extract request failed: %v", err)
	}
	defer extractResp.Body.Close()

	if extractResp.StatusCode != http.StatusOK {
		t.Errorf("expected status 200, got %d", extractResp.StatusCode)
	}
}
