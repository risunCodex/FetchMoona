package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"

	"fetchmoona/internal/accounts"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/security"
)

type accountBillingStore interface {
	ResolveAPIKey(context.Context, string) (accounts.ResolvedAPIKey, error)
	Consume(context.Context, accounts.ConsumeInput) (accounts.ConsumeResult, error)
	ConsumeGuest(context.Context, accounts.GuestConsumeInput) (accounts.GuestConsumeResult, error)
	ConsumeAndWriteUsage(context.Context, accounts.ConsumeInput, accounts.UsageEvent) (accounts.ConsumeResult, error)
	WriteUsageEvent(context.Context, accounts.UsageEvent) error
}

type apiAccountStore interface {
	accountBillingStore
	accountKeyStore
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
}

func newAccountBilling(store accountBillingStore, log *slog.Logger, telemetryPepper string) *accountBilling {
	return &accountBilling{
		store:           store,
		log:             log,
		telemetryPepper: telemetryPepper,
	}
}

func (b *accountBilling) PublicIdentity() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attribution, ok := b.resolvePublicAPIKey(w, r)
			if !ok {
				return
			}
			next.ServeHTTP(w, r.WithContext(withAccountAttribution(r.Context(), attribution)))
		})
	}
}

func (b *accountBilling) PublicBill(operation string, valid billableRequestValidator) Middleware {
	return b.bill(operation, accounts.ChannelAPI, valid, func(w http.ResponseWriter, r *http.Request) (accountAttribution, bool) {
		return b.resolvePublicAPIKey(w, r)
	})
}

func (b *accountBilling) WebBill(operation string, valid billableRequestValidator) Middleware {
	return b.bill(operation, accounts.ChannelWeb, valid, func(w http.ResponseWriter, r *http.Request) (accountAttribution, bool) {
		if InternalChannelFromContext(r.Context()) != "web" {
			WriteError(w, http.StatusUnauthorized, "unauthorized", "unauthorized", 0)
			return accountAttribution{}, false
		}
		return accountAttribution{userID: InternalAccountIDFromContext(r.Context())}, true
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
				ctx = withUserID(ctx, attribution.userID)
			}
			if attribution.apiKeyID != "" {
				ctx = withKeyID(ctx, attribution.apiKeyID)
			}
			r = r.WithContext(ctx)

			if !valid(r) {
				next.ServeHTTP(w, r)
				return
			}

			if operation == "extract" {
				if _, cached := r.Context().Value(cachedExtractContextKey{}).(*extract.Result); cached {
					next.ServeHTTP(w, r)
					return
				}
			}

			if attribution.userID == "" {
				b.billGuest(w, r, channel, operation, next)
				return
			}
			b.recordPostExecutionFailure(next, w, r, attribution, channel, operation)
		})
	}
}

func (b *accountBilling) billGuest(w http.ResponseWriter, r *http.Request, channel accounts.Channel, operation string, next http.Handler) {
	identityHash := accounts.HashCredential(clientIP(r))
	result, err := b.store.ConsumeGuest(r.Context(), accounts.GuestConsumeInput{
		Channel:      channel,
		IdentityHash: identityHash,
		Operation:    operation,
	})
	if err != nil {
		b.respondGuestConsumeError(w, result, err)
		return
	}
	b.writeUsage(r, accountAttribution{userID: ""}, channel, operation, accounts.UsageAllowed, http.StatusOK, result.Used)
	next.ServeHTTP(w, r)
}

func (b *accountBilling) resolvePublicAPIKey(w http.ResponseWriter, r *http.Request) (accountAttribution, bool) {
	rawKey := r.Header.Get("X-User-API-Key")
	if rawKey == "" {
		return accountAttribution{}, true
	}
	resolved, err := b.store.ResolveAPIKey(r.Context(), rawKey)
	if err != nil {
		if errors.Is(err, accounts.ErrInvalidAPIKey) || errors.Is(err, accounts.ErrAPIKeyRevoked) {
			WriteError(w, http.StatusUnauthorized, "invalid_api_key", "invalid or revoked API key", 0)
			return accountAttribution{}, false
		}
		if errors.Is(err, accounts.ErrUserSuspended) || errors.Is(err, accounts.ErrUserBanned) {
			WriteError(w, http.StatusForbidden, "account_unavailable", "account is not available", 0)
			return accountAttribution{}, false
		}
		b.log.Error("resolve API key", slog.String("error", err.Error()))
		WriteError(w, http.StatusServiceUnavailable, "service_unavailable", "service unavailable", 0)
		return accountAttribution{}, false
	}
	return accountAttribution{
		userID:   resolved.User.ID,
		apiKeyID: resolved.ID,
	}, true
}

func (b *accountBilling) consumeAndRecordAllowed(r *http.Request, attribution accountAttribution, channel accounts.Channel, operation string) (accounts.ConsumeResult, error) {
	if attribution.userID == "" {
		return accounts.ConsumeResult{}, nil
	}
	reqID := RequestIDFrom(r.Context())
	route := r.URL.Path
	ipStr := clientIP(r)
	ua := r.UserAgent()
	var origin, fetchSite string
	if channel == accounts.ChannelWeb {
		origin = r.Header.Get("Origin")
	}
	telemetry := accounts.NormalizeTelemetry(
		netip.MustParseAddr(ipStr),
		ua, origin, fetchSite, b.telemetryPepper,
	)
	cost, costErr := accounts.CostForOperation(operation)
	if costErr != nil {
		cost = 0
	}
	event := accounts.UsageEvent{
		UserID:          attribution.userID,
		APIKeyID:        attribution.apiKeyID,
		Channel:         channel,
		Operation:       operation,
		Cost:            cost,
		Outcome:         accounts.UsageAllowed,
		RequestID:       reqID,
		Route:           route,
		IPPrefix:        telemetry.IPPrefix,
		UserAgentHash:   telemetry.UserAgentHash,
		UserAgentFamily: telemetry.UserAgentFamily,
		Origin:          telemetry.Origin,
		FetchSite:       telemetry.FetchSite,
	}
	event.Outcome = accounts.UsageAllowed
	return b.store.ConsumeAndWriteUsage(r.Context(), accounts.ConsumeInput{
		UserID:    attribution.userID,
		Channel:   channel,
		Operation: operation,
		RequestID: reqID,
	}, event)
}

type quotaErrorData struct {
	Remaining int    `json:"remaining"`
	ResetAt   string `json:"resetAt,omitempty"`
}

func (b *accountBilling) respondGuestConsumeError(w http.ResponseWriter, result accounts.GuestConsumeResult, err error) {
	if errors.Is(err, accounts.ErrQuotaExceeded) {
		WriteError(w, http.StatusTooManyRequests, "quota_exceeded", "guest daily quota exceeded", 0)
		return
	}
	b.log.Error("guest quota consumption", slog.String("error", err.Error()))
	WriteError(w, http.StatusServiceUnavailable, "quota_unavailable", "quota service unavailable", 0)
}

func (b *accountBilling) respondConsumeError(w http.ResponseWriter, result accounts.ConsumeResult, err error) {
	if errors.Is(err, accounts.ErrQuotaExceeded) {
		WriteError(w, http.StatusTooManyRequests, "quota_exceeded", "daily quota exceeded", 0)
		return
	}
	if errors.Is(err, accounts.ErrUserSuspended) || errors.Is(err, accounts.ErrUserBanned) {
		WriteError(w, http.StatusForbidden, "account_unavailable", "account is not available", 0)
		return
	}
	b.log.Error("user quota consumption", slog.String("error", err.Error()))
	WriteError(w, http.StatusServiceUnavailable, "quota_unavailable", "quota service unavailable", 0)
}

func (b *accountBilling) writeDeniedUsage(r *http.Request, attribution accountAttribution, channel accounts.Channel, operation string, consumeErr error) {
	reqID := RequestIDFrom(r.Context())
	route := r.URL.Path
	ipStr := clientIP(r)
	ua := r.UserAgent()
	var origin string
	if channel == accounts.ChannelWeb {
		origin = r.Header.Get("Origin")
	}
	telemetry := accounts.NormalizeTelemetry(
		netip.MustParseAddr(ipStr),
		ua, origin, "", b.telemetryPepper,
	)
	cost := 0
	if consumeErr == nil {
		cost = 1
	}
	event := accounts.UsageEvent{
		UserID:          attribution.userID,
		APIKeyID:        attribution.apiKeyID,
		Channel:         channel,
		Operation:       operation,
		Cost:            cost,
		Outcome:         accounts.UsageDenied,
		ResponseStatus:  http.StatusTooManyRequests,
		RequestID:       reqID,
		Route:           route,
		IPPrefix:        telemetry.IPPrefix,
		UserAgentHash:   telemetry.UserAgentHash,
		UserAgentFamily: telemetry.UserAgentFamily,
		Origin:          telemetry.Origin,
	}
	if err := b.store.WriteUsageEvent(r.Context(), event); err != nil {
		b.log.Error("write denied usage event", slog.String("error", err.Error()))
	}
}

func (b *accountBilling) recordPostExecutionFailure(next http.Handler, w http.ResponseWriter, r *http.Request, attribution accountAttribution, channel accounts.Channel, operation string) {
	rec := &accountStatusRecorder{ResponseWriter: w, status: http.StatusOK}
	result, err := b.consumeAndRecordAllowed(r, attribution, channel, operation)
	if err != nil {
		b.respondConsumeError(w, result, err)
		return
	}
	next.ServeHTTP(rec, r.WithContext(withCost(r.Context(), 0)))

	if rec.status >= 400 {
		b.writeUsage(r, attribution, channel, operation, accounts.UsageFailed, rec.status, result.Used)
	}
}

func (b *accountBilling) writeUsage(r *http.Request, attribution accountAttribution, channel accounts.Channel, operation string, outcome accounts.UsageOutcome, status, cost int) {
	if outcome == accounts.UsageAllowed {
		return
	}
	err := b.store.WriteUsageEvent(r.Context(), accounts.UsageEvent{
		UserID:         attribution.userID,
		APIKeyID:       attribution.apiKeyID,
		Channel:        channel,
		Operation:      operation,
		Cost:           cost,
		Outcome:        outcome,
		ResponseStatus: status,
		RequestID:      RequestIDFrom(r.Context()),
		Route:          r.URL.Path,
	})
	if err != nil {
		b.log.Error("write usage event", slog.String("error", err.Error()))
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
	attr, ok := ctx.Value(accountAttributionContextKey{}).(accountAttribution)
	return attr, ok
}

func validateBillableExtract(r *http.Request) bool {
	var body struct {
		URL string `json:"url"`
	}
	if err := decodeBillableRequest(r, &body); err != nil {
		return false
	}
	return security.ValidateURL(body.URL) == nil
}

func validateBillableDownload(r *http.Request) bool {
	var body struct {
		URL string `json:"url"`
	}
	if err := decodeBillableRequest(r, &body); err != nil {
		return false
	}
	return body.URL != ""
}

func validateBillableMerge(r *http.Request) bool {
	var body struct {
		VideoURL string `json:"video_url"`
		AudioURL string `json:"audio_url"`
	}
	if err := decodeBillableRequest(r, &body); err != nil {
		return false
	}
	if body.VideoURL == "" || body.AudioURL == "" {
		return false
	}
	return security.ValidateURL(body.VideoURL) == nil && security.ValidateURL(body.AudioURL) == nil
}

func validateBillableConvert(r *http.Request) bool {
	var body struct {
		URL string `json:"url"`
	}
	if err := decodeBillableRequest(r, &body); err != nil {
		return false
	}
	return security.ValidateURL(body.URL) == nil
}

func decodeBillableRequest(r *http.Request, target any) error {
	if r.Body == nil || r.ContentLength == 0 {
		return nil
	}
	body, err := readAndRestoreBody(r)
	if err != nil {
		return err
	}
	if len(body) == 0 {
		return nil
	}
	return json.Unmarshal(body, target)
}
