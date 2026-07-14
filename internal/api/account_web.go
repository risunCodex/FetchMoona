package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"fetchmoona/internal/accounts"
)

type webAccountStore interface {
	accountKeyStore
	GetDailyUsage(context.Context, string) (accounts.DailyUsage, error)
	IssueTelegramLinkCode(context.Context, accounts.IssueTelegramLinkCodeInput) (accounts.IssuedTelegramLinkCode, error)
	UnlinkTelegram(context.Context, string, accounts.AuditEvent) error
	SetAccountStatus(context.Context, string, accounts.AccountStatus, accounts.AuditEvent) error
	ListUsageEvents(context.Context, accounts.ListUsageEventsInput) (accounts.UsageEventPage, error)
}

type webAccountHandler struct {
	store webAccountStore
	log   *slog.Logger
}

func newWebAccountHandler(store webAccountStore, log *slog.Logger) *webAccountHandler {
	return &webAccountHandler{store: store, log: log}
}

// TrustedWebAccount verifies the request has already passed V2 HMAC ingress
// and obtains identity solely from that signed context. It deliberately ignores
// every caller-controlled account header and body field.
func TrustedWebAccount() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if InternalChannelFromContext(r.Context()) != "web" {
				WriteError(w, http.StatusUnauthorized, "unauthorized", "unauthorized", 0)
				return
			}
			accountID := InternalAccountIDFromContext(r.Context())
			if accountID == "" {
				WriteError(w, http.StatusUnauthorized, "unauthorized", "account authentication required", 0)
				return
			}
			ctx := withAccountAttribution(r.Context(), accountAttribution{accountID: accountID})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

type accountUsageResponse struct {
	Plan    accounts.Plan        `json:"plan"`
	Daily   accountDailyResponse `json:"daily"`
	ResetAt time.Time            `json:"resetAt"`
}

type accountDailyResponse struct {
	Used         int `json:"used"`
	Limit        int `json:"limit"`
	WebUsed      int `json:"webUsed"`
	APIUsed      int `json:"apiUsed"`
	TelegramUsed int `json:"telegramUsed"`
}

type telegramLinkCodeResponse struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func (h *webAccountHandler) usage(w http.ResponseWriter, r *http.Request) {
	accountID, ok := trustedWebAccountID(r)
	if !ok {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account authentication required")
		return
	}
	usage, err := h.store.GetDailyUsage(r.Context(), accountID)
	if err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, accountUsageResponse{
		Plan: usage.Account.Plan,
		Daily: accountDailyResponse{
			Used:         usage.TotalUsed,
			Limit:        usage.Account.DailyQuotaLimit,
			WebUsed:      usage.WebUsed,
			APIUsed:      usage.APIUsed,
			TelegramUsed: usage.TelegramUsed,
		},
		ResetAt: usage.ResetAt,
	})
}

// activity returns the safe, paginated usage_events projection for the
// authenticated account. It trusts only the HMAC-signed account identity
// resolved by TrustedWebAccount and never reads caller-controlled account
// identifiers from query parameters, headers, or body fields.
func (h *webAccountHandler) activity(w http.ResponseWriter, r *http.Request) {
	accountID, ok := trustedWebAccountID(r)
	if !ok {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account authentication required")
		return
	}
	q := r.URL.Query()
	page, err := strconv.Atoi(q.Get("page"))
	if err != nil {
		page = 0
	}
	perPage, err := strconv.Atoi(q.Get("perPage"))
	if err != nil {
		perPage = 0
	}
	pageResult, err := h.store.ListUsageEvents(r.Context(), accounts.ListUsageEventsInput{
		AccountID: accountID,
		Page:      page,
		PerPage:   perPage,
		Search:    q.Get("search"),
	})
	if err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, pageResult)
}

func (h *webAccountHandler) issueTelegramLinkCode(w http.ResponseWriter, r *http.Request) {
	accountID, ok := trustedWebAccountID(r)
	if !ok {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account authentication required")
		return
	}
	issued, err := h.store.IssueTelegramLinkCode(r.Context(), accounts.IssueTelegramLinkCodeInput{
		AccountID:      accountID,
		ActorAccountID: accountID,
	})
	if err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, telegramLinkCodeResponse{Code: issued.Code, ExpiresAt: issued.ExpiresAt})
}

func (h *webAccountHandler) unlinkTelegram(w http.ResponseWriter, r *http.Request) {
	accountID, ok := trustedWebAccountID(r)
	if !ok {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account authentication required")
		return
	}
	err := h.store.UnlinkTelegram(r.Context(), accountID, accounts.AuditEvent{
		ActorAccountID: accountID,
		ActorKind:      "system",
	})
	if err != nil {
		if errors.Is(err, accounts.ErrTelegramUnlinked) {
			respondErr(r, w, http.StatusNotFound, "not_found", "Telegram account is not linked")
			return
		}
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, map[string]string{"status": "unlinked"})
}

func (h *webAccountHandler) respondAccountError(r *http.Request, w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, accounts.ErrAccountNotFound), errors.Is(err, accounts.ErrAccountSuspended), errors.Is(err, accounts.ErrAccountBanned):
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account is unavailable")
	default:
		h.log.Error("web account request failed", slog.String("path", r.URL.Path), slog.Any("error", err))
		respondErr(r, w, http.StatusServiceUnavailable, "account_unavailable", "account service unavailable")
	}
}

type accountAdminStatusRequest struct {
	OperatorConsoleUserID string `json:"operatorConsoleUserID"`
	Status                string `json:"status"`
	Reason                string `json:"reason"`
}

// adminStatus applies an audited operator lifecycle change to any account. It
// trusts only the console-operator identity carried in the HMAC-signed body and
// never reads caller-controlled account headers.
func (h *webAccountHandler) adminStatus(w http.ResponseWriter, r *http.Request) {
	var request accountAdminStatusRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	if request.OperatorConsoleUserID == "" || request.Reason == "" {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "operator and reason are required")
		return
	}
	status := accounts.AccountStatus(request.Status)
	if status != accounts.AccountActive && status != accounts.AccountSuspended && status != accounts.AccountBanned {
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid account status")
		return
	}
	targetID := r.PathValue("id")
	if err := h.store.SetAccountStatus(r.Context(), targetID, status, accounts.AuditEvent{
		ActorConsoleUserID: request.OperatorConsoleUserID,
		ActorKind:          "console_user",
		Reason:             request.Reason,
	}); err != nil {
		switch {
		case errors.Is(err, accounts.ErrInvalidAccountID), errors.Is(err, accounts.ErrAccountNotFound):
			respondErr(r, w, http.StatusNotFound, "not_found", "account not found")
		case errors.Is(err, accounts.ErrInvalidAccountStatus):
			respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid account status")
		case errors.Is(err, accounts.ErrAccountStatusUnchanged):
			respondOK(r, w, map[string]string{"status": string(status)})
		default:
			h.log.Error("account status change failed", slog.String("account_id", targetID), slog.Any("error", err))
			respondErr(r, w, http.StatusServiceUnavailable, "account_unavailable", "account service unavailable")
		}
		return
	}
	respondOK(r, w, map[string]string{"status": string(status)})
}

func trustedWebAccountID(r *http.Request) (string, bool) {
	attribution, ok := accountAttributionFromContext(r.Context())
	return attribution.accountID, ok && attribution.accountID != ""
}
