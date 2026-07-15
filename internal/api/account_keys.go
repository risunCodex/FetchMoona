package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"fetchmoona/internal/accounts"
)

type accountKeyStore interface {
	accounts.Repository
}

type accountKeysHandler struct {
	store accountKeyStore
	log   *slog.Logger
}

func newAccountKeysHandler(store accountKeyStore, log *slog.Logger) *accountKeysHandler {
	return &accountKeysHandler{store: store, log: log}
}

type accountCreateKeyRequest struct {
	Name string `json:"name"`
}

type accountCreateKeyResponse struct {
	ID        string `json:"id"`
	Key       string `json:"key"`
	ExpiresAt string `json:"expiresAt,omitempty"`
}

type accountRotateKeyRequest struct {
	Name string `json:"name"`
}

type accountListKeysResponse struct {
	Keys []accountKeyInfo `json:"keys"`
}

type accountKeyInfo struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Scopes     []string   `json:"scopes"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	RevokedAt  *time.Time `json:"revokedAt,omitempty"`
}

func (h *accountKeysHandler) create(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	var req accountCreateKeyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(r, w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	name := req.Name
	if name == "" {
		name = "default"
	}
	key, err := h.store.CreateAPIKey(r.Context(), accounts.CreateAPIKeyInput{
		UserID: userID,
		Name:   name,
	})
	if err != nil {
		h.respondCreateError(r, w, err)
		return
	}
	respondOK(r, w, accountCreateKeyResponse{
		ID:  key.ID,
		Key: key.RawKey,
	})
}

func (h *accountKeysHandler) rotate(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	keyID := r.PathValue("id")
	if keyID == "" {
		respondErr(r, w, http.StatusBadRequest, "invalid_request", "key ID is required")
		return
	}
	key, err := h.store.RotateAPIKey(r.Context(), accounts.RotateAPIKeyInput{
		UserID: userID,
		KeyID:  keyID,
	})
	if err != nil {
		h.respondRotateError(r, w, err)
		return
	}
	respondOK(r, w, accountCreateKeyResponse{
		ID:  key.ID,
		Key: key.RawKey,
	})
}

func (h *accountKeysHandler) list(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	keys, err := h.store.ListAPIKeys(r.Context(), userID)
	if err != nil {
		h.respondListError(r, w, err)
		return
	}
	info := make([]accountKeyInfo, 0, len(keys))
	for _, key := range keys {
		info = append(info, accountKeyInfo{
			ID:         key.ID,
			Name:       key.Name,
			Scopes:     key.Scopes,
			CreatedAt:  key.CreatedAt,
			LastUsedAt: key.LastUsedAt,
			RevokedAt:  key.RevokedAt,
		})
	}
	respondOK(r, w, accountListKeysResponse{Keys: info})
}

func (h *accountKeysHandler) revoke(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	keyID := strings.TrimPrefix(r.URL.Path, "/v1/web/auth/keys/")
	if keyID == "" {
		respondErr(r, w, http.StatusBadRequest, "invalid_request", "key ID is required")
		return
	}
	if err := h.store.RevokeAPIKey(r.Context(), accounts.RevokeAPIKeyInput{
		UserID: userID,
		KeyID:  keyID,
	}); err != nil {
		h.respondRevokeError(r, w, err)
		return
	}
	respondOK(r, w, map[string]string{"status": "revoked"})
}

func (h *accountKeysHandler) respondCreateError(r *http.Request, w http.ResponseWriter, err error) {
	switch {
	case strings.Contains(err.Error(), "not found"):
		respondErr(r, w, http.StatusNotFound, "not_found", err.Error())
	case strings.Contains(err.Error(), "name"):
		respondErr(r, w, http.StatusBadRequest, "invalid_name", "invalid API key name")
	case strings.Contains(err.Error(), "suspended") || strings.Contains(err.Error(), "banned"):
		respondErr(r, w, http.StatusForbidden, "account_unavailable", "account is not available")
	default:
		h.log.Error("create API key error", slog.String("error", err.Error()))
		respondErr(r, w, http.StatusServiceUnavailable, "service_unavailable", "service unavailable")
	}
}

func (h *accountKeysHandler) respondRotateError(r *http.Request, w http.ResponseWriter, err error) {
	switch {
	case strings.Contains(err.Error(), "not found"):
		respondErr(r, w, http.StatusNotFound, "not_found", err.Error())
	default:
		h.log.Error("rotate API key error", slog.String("error", err.Error()))
		respondErr(r, w, http.StatusServiceUnavailable, "service_unavailable", "service unavailable")
	}
}

func (h *accountKeysHandler) respondRevokeError(r *http.Request, w http.ResponseWriter, err error) {
	switch {
	case strings.Contains(err.Error(), "not found"):
		respondErr(r, w, http.StatusNotFound, "not_found", err.Error())
	default:
		h.log.Error("revoke API key error", slog.String("error", err.Error()))
		respondErr(r, w, http.StatusServiceUnavailable, "service_unavailable", "service unavailable")
	}
}

func (h *accountKeysHandler) respondListError(r *http.Request, w http.ResponseWriter, err error) {
	h.log.Error("list API keys error", slog.String("error", err.Error()))
	respondErr(r, w, http.StatusServiceUnavailable, "service_unavailable", "service unavailable")
}
