package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"fetchmoona/internal/accounts"
)

type webAccountStore interface {
	GetUser(ctx context.Context, userID string) (accounts.User, error)
	GetUserByEmail(ctx context.Context, email string) (accounts.User, error)
	GetUserByUsername(ctx context.Context, username string) (accounts.User, error)
	CreateUser(ctx context.Context, email, username, passwordHash string) (accounts.User, error)
	SetUserStatus(ctx context.Context, userID string, status accounts.UserStatus, audit accounts.AuditEvent) error
	GetDailyUsage(ctx context.Context, userID string) (accounts.DailyUsage, error)
	ListAPIKeys(ctx context.Context, userID string) ([]accounts.APIKey, error)
	UpsertTelegramIdentity(ctx context.Context, input accounts.TelegramIdentityInput) (accounts.TelegramIdentity, error)
	ResolveTelegramIdentity(ctx context.Context, telegramID int64) (accounts.TelegramIdentity, error)
	IssueTelegramLinkCode(ctx context.Context, input accounts.IssueTelegramLinkCodeInput) (accounts.IssuedTelegramLinkCode, error)
	ConsumeTelegramLinkCode(ctx context.Context, input accounts.ConsumeTelegramLinkCodeInput) (accounts.TelegramIdentity, error)
	UnlinkTelegram(ctx context.Context, userID string, actor accounts.AuditEvent) error
	ListUsageEvents(ctx context.Context, input accounts.ListUsageEventsInput) (accounts.UsageEventPage, error)
	WriteUsageEvent(ctx context.Context, event accounts.UsageEvent) error
	WriteAuditEvent(ctx context.Context, event accounts.AuditEvent) error
}

type webAccountHandler struct {
	store webAccountStore
	log   *slog.Logger
}

func newWebAccountHandler(store webAccountStore, log *slog.Logger) *webAccountHandler {
	return &webAccountHandler{store: store, log: log}
}

func (h *webAccountHandler) getDailyUsage(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	usage, err := h.store.GetDailyUsage(r.Context(), userID)
	if err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, usage)
}

func (h *webAccountHandler) getDailyUsageRange(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	usage, err := h.store.GetDailyUsage(r.Context(), userID)
	if err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, usage)
}

func (h *webAccountHandler) usage(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	usage, err := h.store.GetDailyUsage(r.Context(), userID)
	if err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, usage)
}

func (h *webAccountHandler) activity(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	r.ParseForm()
	var input accounts.ListUsageEventsInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		input = accounts.ListUsageEventsInput{
			UserID:  userID,
			Page:    1,
			PerPage: 20,
		}
	}
	input.UserID = userID
	page, err := h.store.ListUsageEvents(r.Context(), input)
	if err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, page)
}

func (h *webAccountHandler) issueTelegramLinkCode(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	var req struct {
		AuditReason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		req.AuditReason = ""
	}
	code, err := h.store.IssueTelegramLinkCode(r.Context(), accounts.IssueTelegramLinkCodeInput{
		UserID:      userID,
		ActorUserID: userID,
		AuditReason: req.AuditReason,
	})
	if err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, code)
}

func (h *webAccountHandler) unlinkTelegram(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	if err := h.store.UnlinkTelegram(r.Context(), userID, accounts.AuditEvent{
		ActorUserID: userID,
	}); err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, map[string]string{"status": "unlinked"})
}

func (h *webAccountHandler) respondAccountError(r *http.Request, w http.ResponseWriter, err error) {
	switch {
	case strings.Contains(err.Error(), "not found"):
		respondErr(r, w, http.StatusNotFound, "not_found", err.Error())
	case strings.Contains(err.Error(), "quota"):
		respondErr(r, w, http.StatusTooManyRequests, "quota_exceeded", "daily quota exceeded")
	case strings.Contains(err.Error(), "suspended") || strings.Contains(err.Error(), "banned"):
		respondErr(r, w, http.StatusForbidden, "account_unavailable", "account is not available")
	default:
		h.log.Error("account handler error", slog.String("error", err.Error()))
		respondErr(r, w, http.StatusServiceUnavailable, "service_unavailable", "service unavailable")
	}
}

type accountAdminStatusRequest struct {
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	ActorID string `json:"actor_id,omitempty"`
}

func (h *webAccountHandler) adminStatus(w http.ResponseWriter, r *http.Request) {
	operatorUserID := InternalAccountIDFromContext(r.Context())
	if operatorUserID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	var req accountAdminStatusRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(r, w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	targetID := strings.TrimPrefix(r.URL.Path, "/v1/web/account/status/")
	if targetID == "" {
		respondErr(r, w, http.StatusBadRequest, "invalid_target", "invalid target user ID")
		return
	}
	status := accounts.UserStatus(req.Status)
	if err := h.store.SetUserStatus(r.Context(), targetID, status, accounts.AuditEvent{
		ActorUserID: operatorUserID,
		Reason:      req.Reason,
	}); err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, map[string]string{"status": string(status)})
}

func trustedWebAccountID(r *http.Request) (string, bool) {
	return InternalAccountIDFromContext(r.Context()), true
}
