package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"fetchmoona/internal/accounts"
)

type accountBillingStore interface {
	ResolveAPIKey(context.Context, string) (accounts.ResolvedAPIKey, error)
	Consume(context.Context, accounts.ConsumeInput) (accounts.ConsumeResult, error)
	ConsumeGuest(context.Context, accounts.GuestConsumeInput) (accounts.GuestConsumeResult, error)
	ConsumeAndWriteUsage(context.Context, accounts.ConsumeInput, accounts.UsageEvent) (accounts.ConsumeResult, error)
	WriteUsageEvent(context.Context, accounts.UsageEvent) error
}

type accountKeyStore interface {
	CreateAPIKey(context.Context, accounts.CreateAPIKeyInput) (accounts.CreatedAPIKey, error)
	RotateAPIKey(context.Context, accounts.RotateAPIKeyInput) (accounts.CreatedAPIKey, error)
	ListAPIKeys(context.Context, string) ([]accounts.APIKey, error)
	RevokeAPIKey(context.Context, accounts.RevokeAPIKeyInput) error
	GetUser(context.Context, string) (accounts.User, error)
}

type accountAttribution struct {
	userID   string
	apiKeyID string
}

type accountAttributionContextKey struct{}
type billableRequestValidator func(*http.Request) bool

type accountBilling struct {
	store           accountBillingStore
	log             *slog.Logger
	telemetryPepper string
	keyToucher      keyToucher
}

type keyToucher interface {
	Touch(keyID string)
}

func newAccountBilling(store accountBillingStore, log *slog.Logger, telemetryPepper string) *accountBilling {
	var toucher keyToucher
	if t, ok := store.(keyToucher); ok {
		toucher = t
	}
	return &accountBilling{store: store, log: log, telemetryPepper: telemetryPepper, keyToucher: toucher}
}

// PublicIdentity enforces authentication on the public root /v1/* API
// routes. It requires the X-User-API-Key header to be present and resolve to
// a valid user-scoped API key. Guest access (no header / IP-hash quota) is
// NOT permitted on these routes; clients without a key must use the BFF
// routes under /v1/web/* (Turnstile-gated guest JWT) for unauthenticated flows.
func (b *accountBilling) PublicIdentity() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attribution, ok := b.resolvePublicAPIKey(w, r)
			if !ok {
				return
			}
			ctx := withAccountAttribution(r.Context(), attribution)
			ctx = context.WithValue(ctx, internalChannelKey, string(accounts.ChannelAPI))
			if attribution.userID != "" {
				ctx = context.WithValue(ctx, userIDKey, attribution.userID)
				ctx = context.WithValue(ctx, internalAccountIDKey, attribution.userID)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func (b *accountBilling) PublicBill(operation string, valid billableRequestValidator) Middleware {
	return b.bill(operation, accounts.ChannelAPI, valid, func(w http.ResponseWriter, r *http.Request) (accountAttribution, bool) {
		return b.resolvePublicAPIKey(w, r)
	})
}

func (b *accountBilling) bill(operation string, channel accounts.Channel, valid billableRequestValidator, attributionFor func(http.ResponseWriter, *http.Request) (accountAttribution, bool)) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attribution, ok := attributionFor(w, r)
			if !ok {
				return
			}
			ctx := withAccountAttribution(r.Context(), attribution)
			if attribution.userID != "" {
				ctx = context.WithValue(ctx, userIDKey, attribution.userID)
				ctx = context.WithValue(ctx, internalAccountIDKey, attribution.userID)
			}
			if attribution.apiKeyID != "" {
				ctx = context.WithValue(ctx, internalChannelKey, string(channel))
			} else if InternalChannelFromContext(ctx) == "" {
				ctx = context.WithValue(ctx, internalChannelKey, string(channel))
			}
			r = r.WithContext(ctx)
			if !valid(r) {
				next.ServeHTTP(w, r)
				return
			}
			if attribution.userID == "" {
				result, err := b.store.ConsumeGuest(r.Context(), accounts.GuestConsumeInput{
					Channel: channel, IdentityHash: accounts.HashCredential(string(channel) + ":" + clientIP(r)), Operation: operation,
				})
				if err != nil {
					b.respondGuestConsumeError(w, result, err)
					return
				}
				next.ServeHTTP(w, r)
				return
			}
			if result, err := b.consumeAndRecordAllowed(r, attribution, channel, operation); err != nil {
				b.writeDeniedUsage(r, attribution, channel, operation, err)
				b.respondConsumeError(w, result, err)
				return
			}
			b.recordPostExecutionFailure(next, w, r, attribution, channel, operation)
		})
	}
}

// resolvePublicAPIKey extracts the X-User-API-Key header and resolves it
// against the account store. It rejects requests with no header, an
// empty/whitespace header, multiple header values, or an invalid/revoked key
// with HTTP 401 ("unauthorized"). Guest access is not allowed on public root
// /v1/* routes; callers without an API key must use the BFF /v1/web/* routes
// instead.
func (b *accountBilling) resolvePublicAPIKey(w http.ResponseWriter, r *http.Request) (accountAttribution, bool) {
	values := r.Header.Values("X-User-API-Key")
	if len(values) == 0 {
		WriteError(w, http.StatusUnauthorized, "unauthorized", "API key is required for this endpoint", 0)
		return accountAttribution{}, false
	}
	if len(values) != 1 || strings.TrimSpace(values[0]) == "" {
		WriteError(w, http.StatusUnauthorized, "unauthorized", "invalid or revoked API key", 0)
		return accountAttribution{}, false
	}
	resolved, err := b.store.ResolveAPIKey(r.Context(), values[0])
	if err == nil {
		if b.keyToucher != nil {
			b.keyToucher.Touch(resolved.APIKey.ID)
		}
		return accountAttribution{userID: resolved.User.ID, apiKeyID: resolved.APIKey.ID}, true
	}
	if errors.Is(err, accounts.ErrInvalidAPIKey) || errors.Is(err, accounts.ErrAPIKeyRevoked) ||
		errors.Is(err, accounts.ErrUserSuspended) || errors.Is(err, accounts.ErrUserBanned) ||
		errors.Is(err, accounts.ErrUserNotFound) {
		WriteError(w, http.StatusUnauthorized, "unauthorized", "invalid or revoked API key", 0)
		return accountAttribution{}, false
	}
	b.log.Error("account API key resolution failed", slog.String("operation", r.Method+" "+r.URL.Path), slog.Any("error", err))
	WriteError(w, http.StatusServiceUnavailable, "account_unavailable", "account service unavailable", 0)
	return accountAttribution{}, false
}

func (b *accountBilling) consumeAndRecordAllowed(r *http.Request, attribution accountAttribution, channel accounts.Channel, operation string) (accounts.ConsumeResult, error) {
	cost, err := accounts.CostForOperation(operation)
	if err != nil {
		return accounts.ConsumeResult{}, err
	}
	address, _ := netip.ParseAddr(clientIP(r))
	telemetry := accounts.NormalizeTelemetry(address, r.UserAgent(), r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site"), b.telemetryPepper)
	return b.store.ConsumeAndWriteUsage(r.Context(), accounts.ConsumeInput{
		UserID: attribution.userID, Channel: channel, Operation: operation, RequestID: RequestIDFrom(r.Context()),
	}, accounts.UsageEvent{
		UserID: attribution.userID, APIKeyID: attribution.apiKeyID, Channel: channel, Operation: operation, Cost: cost, Outcome: accounts.UsageAllowed,
		RequestID: RequestIDFrom(r.Context()), Route: r.URL.Path, IPPrefix: telemetry.IPPrefix, UserAgentHash: telemetry.UserAgentHash,
		UserAgentFamily: telemetry.UserAgentFamily, Origin: telemetry.Origin, FetchSite: telemetry.FetchSite,
	})
}

type quotaErrorData struct {
	Plan    string    `json:"plan"`
	Used    int       `json:"used"`
	Limit   int       `json:"limit"`
	ResetAt time.Time `json:"resetAt,omitempty"`
}

func (b *accountBilling) respondGuestConsumeError(w http.ResponseWriter, result accounts.GuestConsumeResult, err error) {
	if errors.Is(err, accounts.ErrQuotaExceeded) {
		WriteErrorData(w, http.StatusTooManyRequests, "quota_exhausted", "Your daily allowance has been exhausted. Sign in for more free quota allowance.", quotaErrorData{Plan: result.Plan, Used: result.Used, Limit: result.Limit, ResetAt: result.ResetAt}, 0)
		return
	}
	b.log.Error("guest quota consumption failed", slog.Any("error", err))
	WriteError(w, http.StatusServiceUnavailable, "account_unavailable", "account service unavailable", 0)
}

func (b *accountBilling) respondConsumeError(w http.ResponseWriter, result accounts.ConsumeResult, err error) {
	switch {
	case errors.Is(err, accounts.ErrQuotaExceeded):
		WriteErrorData(w, http.StatusTooManyRequests, "quota_exhausted", "Your daily account allowance has been exhausted. Wait for the UTC reset or upgrade your plan.", quotaErrorData{Plan: result.Plan, Used: result.Used, Limit: result.Limit, ResetAt: result.ResetAt}, 0)
	case errors.Is(err, accounts.ErrUserNotFound), errors.Is(err, accounts.ErrUserSuspended), errors.Is(err, accounts.ErrUserBanned):
		WriteError(w, http.StatusUnauthorized, "unauthorized", "account is unavailable", 0)
	default:
		b.log.Error("account quota consumption failed", slog.Any("error", err))
		WriteError(w, http.StatusServiceUnavailable, "account_unavailable", "account service unavailable", 0)
	}
}

func (b *accountBilling) writeDeniedUsage(r *http.Request, attribution accountAttribution, channel accounts.Channel, operation string, consumeErr error) {
	if !errors.Is(consumeErr, accounts.ErrQuotaExceeded) {
		return
	}
	b.writeUsage(r, attribution, channel, operation, accounts.UsageDenied, http.StatusTooManyRequests, 0)
}

func (b *accountBilling) recordPostExecutionFailure(next http.Handler, w http.ResponseWriter, r *http.Request, attribution accountAttribution, channel accounts.Channel, operation string) {
	recorder := &accountStatusRecorder{ResponseWriter: w, status: http.StatusOK}
	completed := false
	defer func() {
		if completed && recorder.status < http.StatusBadRequest {
			return
		}
		cost, err := accounts.CostForOperation(operation)
		if err != nil {
			return
		}
		b.writeUsage(r, attribution, channel, operation, accounts.UsageFailed, recorder.status, cost)
	}()
	next.ServeHTTP(recorder, r)
	completed = true
}

func (b *accountBilling) writeUsage(r *http.Request, attribution accountAttribution, channel accounts.Channel, operation string, outcome accounts.UsageOutcome, status, cost int) {
	address, _ := netip.ParseAddr(clientIP(r))
	telemetry := accounts.NormalizeTelemetry(address, r.UserAgent(), r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site"), b.telemetryPepper)
	if err := b.store.WriteUsageEvent(r.Context(), accounts.UsageEvent{
		UserID: attribution.userID, APIKeyID: attribution.apiKeyID, Channel: channel, Operation: operation, Cost: cost, Outcome: outcome,
		ResponseStatus: status, RequestID: RequestIDFrom(r.Context()), Route: r.URL.Path, IPPrefix: telemetry.IPPrefix,
		UserAgentHash: telemetry.UserAgentHash, UserAgentFamily: telemetry.UserAgentFamily, Origin: telemetry.Origin, FetchSite: telemetry.FetchSite,
	}); err != nil {
		b.log.Error("account usage event write failed", slog.String("operation", operation), slog.Any("error", err))
	}
}

type accountStatusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *accountStatusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func withAccountAttribution(ctx context.Context, attribution accountAttribution) context.Context {
	return context.WithValue(ctx, accountAttributionContextKey{}, attribution)
}

func accountAttributionFromContext(ctx context.Context) (accountAttribution, bool) {
	attribution, ok := ctx.Value(accountAttributionContextKey{}).(accountAttribution)
	return attribution, ok
}

func validateBillableExtract(r *http.Request) bool {
	var request struct {
		URL string `json:"url"`
	}
	return decodeBillableRequest(r, &request) == nil && strings.TrimSpace(request.URL) != ""
}

func decodeBillableRequest(r *http.Request, target any) error {
	rawBody, err := readAndRestoreBody(r)
	if err != nil {
		return err
	}
	return json.NewDecoder(bytes.NewReader(rawBody)).Decode(target)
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
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account authentication required")
		return
	}
	var request accountCreateKeyRequest
	if decoded, derr := DecodeJSONBody[accountCreateKeyRequest](w, r); derr != nil {
		respondDomainErr(r, w, derr)
		return
	} else {
		request = decoded
	}
	created, err := h.store.CreateAPIKey(r.Context(), accounts.CreateAPIKeyInput{UserID: userID, Name: request.Name, ActorUserID: userID})
	if err != nil {
		h.respondCreateError(r, w, err)
		return
	}
	respondOK(r, w, accountCreateKeyResponse{KeyID: created.ID, APIKey: created.RawKey, Name: created.Name})
}

func (h *accountKeysHandler) rotate(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account authentication required")
		return
	}
	var request struct {
		Name string `json:"name"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if decoded, derr := DecodeJSONBody[struct {
			Name string `json:"name"`
		}](w, r); derr != nil {
			respondDomainErr(r, w, derr)
			return
		} else {
			request = decoded
		}
	}
	created, err := h.store.RotateAPIKey(r.Context(), accounts.RotateAPIKeyInput{KeyID: r.PathValue("id"), UserID: userID, Name: request.Name, ActorUserID: userID})
	if err != nil {
		h.respondRotateError(r, w, err)
		return
	}
	respondOK(r, w, accountCreateKeyResponse{KeyID: created.ID, APIKey: created.RawKey, Name: created.Name})
}

func (h *accountKeysHandler) list(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account authentication required")
		return
	}
	keys, err := h.store.ListAPIKeys(r.Context(), userID)
	if err != nil {
		h.log.Error("list account API keys failed", slog.Any("error", err))
		respondErr(r, w, http.StatusServiceUnavailable, "account_unavailable", "account service unavailable")
		return
	}
	views := make([]accountKeyInfo, 0, len(keys))
	for _, key := range keys {
		views = append(views, accountKeyInfo{ID: key.ID, Name: key.Name, CreatedAt: key.CreatedAt, LastUsedAt: key.LastUsedAt, Revoked: key.RevokedAt != nil})
	}
	respondOK(r, w, accountListKeysResponse{Keys: views})
}

func (h *accountKeysHandler) revoke(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account authentication required")
		return
	}
	keyID := r.PathValue("id")
	if err := h.store.RevokeAPIKey(r.Context(), accounts.RevokeAPIKeyInput{KeyID: keyID, UserID: userID, ActorUserID: userID}); err != nil {
		if errors.Is(err, accounts.ErrAPIKeyNotFound) || errors.Is(err, accounts.ErrInvalidUserID) {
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
	case errors.Is(err, accounts.ErrAPIKeyNotFound), errors.Is(err, accounts.ErrInvalidUserID):
		respondErr(r, w, http.StatusNotFound, "not_found", "API key not found or already revoked")
	case errors.Is(err, accounts.ErrInvalidKeyName):
		respondErr(r, w, http.StatusBadRequest, "bad_request", "invalid API key name")
	case errors.Is(err, accounts.ErrUserNotFound), errors.Is(err, accounts.ErrUserSuspended), errors.Is(err, accounts.ErrUserBanned):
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
	case errors.Is(err, accounts.ErrAPIKeyNotAllowed):
		respondErr(r, w, http.StatusForbidden, "forbidden", "API keys require a premium or max plan")
	case errors.Is(err, accounts.ErrAPIKeyLimitReached):
		respondErr(r, w, http.StatusConflict, "limit_reached", "API key limit reached for this plan")
	case errors.Is(err, accounts.ErrUserNotFound), errors.Is(err, accounts.ErrUserSuspended), errors.Is(err, accounts.ErrUserBanned):
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "account is unavailable")
	default:
		h.log.Error("create account API key failed", slog.Any("error", err))
		respondErr(r, w, http.StatusServiceUnavailable, "account_unavailable", "account service unavailable")
	}
}
