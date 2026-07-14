package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"fetchmoona/internal/accounts"
)

type accountKeyStore interface {
	CreateAPIKey(rctx context.Context, input accounts.CreateAPIKeyInput) (accounts.CreatedAPIKey, error)
	RotateAPIKey(rctx context.Context, input accounts.RotateAPIKeyInput) (accounts.CreatedAPIKey, error)
	ListAPIKeys(rctx context.Context, accountID string) ([]accounts.APIKey, error)
	RevokeAPIKey(rctx context.Context, input accounts.RevokeAPIKeyInput) error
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
	KeyID  string `json:"keyId"`
	APIKey string `json:"apiKey"`
	Name   string `json:"name"`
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
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
	Revoked    bool       `json:"revoked"`
}

func (h *accountKeysHandler) create(w http.ResponseWriter, r *http.Request) {
	attribution, ok := accountAttributionFromContext(r.Context())
	if !ok || attribution.accountID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account authentication required")
		return
	}
	var request accountCreateKeyRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	created, err := h.store.CreateAPIKey(r.Context(), accounts.CreateAPIKeyInput{
		AccountID:      attribution.accountID,
		Name:           request.Name,
		ActorAccountID: attribution.accountID,
	})
	if err != nil {
		h.respondCreateError(r, w, err)
		return
	}
	respondOK(r, w, accountCreateKeyResponse{KeyID: created.ID, APIKey: created.RawKey, Name: created.Name})
}

func (h *accountKeysHandler) rotate(w http.ResponseWriter, r *http.Request) {
	attribution, ok := accountAttributionFromContext(r.Context())
	if !ok || attribution.accountID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account authentication required")
		return
	}
	var request accountRotateKeyRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	created, err := h.store.RotateAPIKey(r.Context(), accounts.RotateAPIKeyInput{
		KeyID:          r.PathValue("id"),
		AccountID:      attribution.accountID,
		Name:           request.Name,
		ActorAccountID: attribution.accountID,
	})
	if err != nil {
		h.respondRotateError(r, w, err)
		return
	}
	respondOK(r, w, accountCreateKeyResponse{KeyID: created.ID, APIKey: created.RawKey, Name: created.Name})
}

func (h *accountKeysHandler) list(w http.ResponseWriter, r *http.Request) {
	attribution, ok := accountAttributionFromContext(r.Context())
	if !ok || attribution.accountID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account authentication required")
		return
	}
	keys, err := h.store.ListAPIKeys(r.Context(), attribution.accountID)
	if err != nil {
		h.log.Error("list account API keys failed", slog.Any("error", err))
		respondErr(r, w, http.StatusServiceUnavailable, "account_unavailable", "account service unavailable")
		return
	}
	views := make([]accountKeyInfo, 0, len(keys))
	for _, key := range keys {
		views = append(views, accountKeyInfo{
			ID:         key.ID,
			Name:       key.Name,
			CreatedAt:  key.CreatedAt,
			LastUsedAt: key.LastUsedAt,
			Revoked:    key.RevokedAt != nil,
		})
	}
	respondOK(r, w, accountListKeysResponse{Keys: views})
}

func (h *accountKeysHandler) revoke(w http.ResponseWriter, r *http.Request) {
	attribution, ok := accountAttributionFromContext(r.Context())
	if !ok || attribution.accountID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account authentication required")
		return
	}
	keyID := r.PathValue("id")
	if err := h.store.RevokeAPIKey(r.Context(), accounts.RevokeAPIKeyInput{
		KeyID:          keyID,
		AccountID:      attribution.accountID,
		ActorAccountID: attribution.accountID,
	}); err != nil {
		if errors.Is(err, accounts.ErrAPIKeyNotFound) || errors.Is(err, accounts.ErrInvalidAccountID) {
			respondErr(r, w, http.StatusNotFound, "not_found", "API key not found or already revoked")
			return
		}
		h.log.Error("revoke account API key failed", slog.String("key_id", keyID), slog.Any("error", err))
		respondErr(r, w, http.StatusServiceUnavailable, "account_unavailable", "account service unavailable")
		return
	}
	respondOK(r, w, map[string]string{"status": "revoked", "keyId": keyID})
}

func (h *accountKeysHandler) respondRotateError(r *http.Request, w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, accounts.ErrAPIKeyNotFound), errors.Is(err, accounts.ErrInvalidAccountID):
		respondErr(r, w, http.StatusNotFound, "not_found", "API key not found or already revoked")
	case errors.Is(err, accounts.ErrInvalidKeyName):
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid API key name")
	case errors.Is(err, accounts.ErrAccountNotFound), errors.Is(err, accounts.ErrAccountSuspended), errors.Is(err, accounts.ErrAccountBanned):
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account is unavailable")
	default:
		h.log.Error("rotate account API key failed", slog.Any("error", err))
		respondErr(r, w, http.StatusServiceUnavailable, "account_unavailable", "account service unavailable")
	}
}

func (h *accountKeysHandler) respondCreateError(r *http.Request, w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, accounts.ErrInvalidKeyName):
		respondErr(r, w, http.StatusBadRequest, "bad_request", "name is required")
	case errors.Is(err, accounts.ErrAccountNotFound), errors.Is(err, accounts.ErrAccountSuspended), errors.Is(err, accounts.ErrAccountBanned):
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account is unavailable")
	default:
		h.log.Error("create account API key failed", slog.Any("error", err))
		respondErr(r, w, http.StatusServiceUnavailable, "account_unavailable", "account service unavailable")
	}
}
