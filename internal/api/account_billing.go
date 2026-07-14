package api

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
	"fetchmoona/internal/extract"
	"fetchmoona/internal/ffmpeg"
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
	accountID string
	apiKeyID  string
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

// PublicIdentity validates a supplied public API key without spending quota.
// It protects non-billable routes from accepting an invalid credential as a guest.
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

// PublicBill resolves a supplied account key, validates the request body, and
// atomically consumes the canonical API quota immediately before execution.
func (b *accountBilling) PublicBill(operation string, valid billableRequestValidator) Middleware {
	return b.bill(operation, accounts.ChannelAPI, valid, func(w http.ResponseWriter, r *http.Request) (accountAttribution, bool) {
		return b.resolvePublicAPIKey(w, r)
	})
}

// WebBill consumes quota only from HMAC-verified Nuxt account attribution.
// Public X-DA headers never populate this context and therefore cannot charge
// or impersonate an account on a programmatic route.
func (b *accountBilling) WebBill(operation string, valid billableRequestValidator) Middleware {
	return b.bill(operation, accounts.ChannelWeb, valid, func(w http.ResponseWriter, r *http.Request) (accountAttribution, bool) {
		if InternalChannelFromContext(r.Context()) != "web" {
			WriteError(w, http.StatusUnauthorized, "unauthorized", "unauthorized", 0)
			return accountAttribution{}, false
		}
		return accountAttribution{accountID: InternalAccountIDFromContext(r.Context())}, true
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
			if attribution.accountID != "" {
				ctx = withUserID(ctx, attribution.accountID)
			}
			if attribution.apiKeyID != "" {
				ctx = withKeyID(ctx, attribution.apiKeyID)
			}
			r = r.WithContext(ctx)

			// Invalid JSON, URLs, and formats are not billable. The handler still
			// owns the client response and sees the restored body unchanged.
			if !valid(r) {
				next.ServeHTTP(w, r)
				return
			}

			// The extract handler validates all cached media URLs and marks only a
			// usable cache hit. Those hits are served without quota consumption.
			if operation == "extract" {
				if _, cached := r.Context().Value(cachedExtractContextKey{}).(*extract.Result); cached {
					next.ServeHTTP(w, r)
					return
				}
			}

			if attribution.accountID == "" {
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

func (b *accountBilling) resolvePublicAPIKey(w http.ResponseWriter, r *http.Request) (accountAttribution, bool) {
	values := r.Header.Values("X-User-API-Key")
	if len(values) == 0 {
		return accountAttribution{}, true
	}
	if len(values) != 1 || strings.TrimSpace(values[0]) == "" {
		WriteError(w, http.StatusUnauthorized, "unauthorized", "invalid or revoked API key", 0)
		return accountAttribution{}, false
	}

	resolved, err := b.store.ResolveAPIKey(r.Context(), values[0])
	if err == nil {
		return accountAttribution{accountID: resolved.Account.ID, apiKeyID: resolved.APIKey.ID}, true
	}
	if errors.Is(err, accounts.ErrInvalidAPIKey) || errors.Is(err, accounts.ErrAPIKeyRevoked) ||
		errors.Is(err, accounts.ErrAccountSuspended) || errors.Is(err, accounts.ErrAccountBanned) ||
		errors.Is(err, accounts.ErrAccountNotFound) {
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
	result, err := b.store.ConsumeAndWriteUsage(r.Context(), accounts.ConsumeInput{AccountID: attribution.accountID, Channel: channel, Operation: operation, RequestID: RequestIDFrom(r.Context())}, accounts.UsageEvent{
		AccountID: attribution.accountID, APIKeyID: attribution.apiKeyID, Channel: channel, Operation: operation, Cost: cost, Outcome: accounts.UsageAllowed,
		RequestID: RequestIDFrom(r.Context()), Route: r.URL.Path, IPPrefix: telemetry.IPPrefix, UserAgentHash: telemetry.UserAgentHash,
		UserAgentFamily: telemetry.UserAgentFamily, Origin: telemetry.Origin, FetchSite: telemetry.FetchSite,
	})
	return result, err
}

type quotaErrorData struct {
	Plan    string    `json:"plan"`
	Used    int       `json:"used"`
	Limit   int       `json:"limit"`
	ResetAt time.Time `json:"resetAt,omitempty"`
}

func (b *accountBilling) respondGuestConsumeError(w http.ResponseWriter, result accounts.GuestConsumeResult, err error) {
	if errors.Is(err, accounts.ErrQuotaExceeded) {
		WriteErrorData(w, http.StatusTooManyRequests, "quota_exhausted", "guest daily quota exhausted", quotaErrorData{Plan: result.Plan, Used: result.Used, Limit: result.Limit, ResetAt: result.ResetAt}, 0)
		return
	}
	b.log.Error("guest quota consumption failed", slog.Any("error", err))
	WriteError(w, http.StatusServiceUnavailable, "account_unavailable", "account service unavailable", 0)
}

func (b *accountBilling) respondConsumeError(w http.ResponseWriter, result accounts.ConsumeResult, err error) {
	switch {
	case errors.Is(err, accounts.ErrQuotaExceeded):
		WriteErrorData(w, http.StatusTooManyRequests, "quota_exhausted", "daily account quota exhausted", quotaErrorData{Plan: result.Plan, Used: result.Used, Limit: result.Limit, ResetAt: result.ResetAt}, 0)
	case errors.Is(err, accounts.ErrAccountNotFound), errors.Is(err, accounts.ErrAccountSuspended), errors.Is(err, accounts.ErrAccountBanned):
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

// recordPostExecutionFailure observes non-atomic handler failure after the
// authoritative allowed charge/event transaction has committed.
func (b *accountBilling) recordPostExecutionFailure(next http.Handler, w http.ResponseWriter, r *http.Request, attribution accountAttribution, channel accounts.Channel, operation string) {
	recorder := &accountStatusRecorder{ResponseWriter: w, status: http.StatusOK}
	completed := false
	defer func() {
		if completed && recorder.status < http.StatusBadRequest {
			return
		}
		cost, err := accounts.CostForOperation(operation)
		if err != nil {
			b.log.Error("account usage operation is invalid", slog.String("operation", operation), slog.Any("error", err))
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
	err := b.store.WriteUsageEvent(r.Context(), accounts.UsageEvent{
		AccountID:       attribution.accountID,
		APIKeyID:        attribution.apiKeyID,
		Channel:         channel,
		Operation:       operation,
		Cost:            cost,
		Outcome:         outcome,
		ResponseStatus:  status,
		RequestID:       RequestIDFrom(r.Context()),
		Route:           r.URL.Path,
		IPPrefix:        telemetry.IPPrefix,
		UserAgentHash:   telemetry.UserAgentHash,
		UserAgentFamily: telemetry.UserAgentFamily,
		Origin:          telemetry.Origin,
		FetchSite:       telemetry.FetchSite,
	})
	if err != nil {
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
	var request extractRequest
	return decodeBillableRequest(r, &request) == nil && request.URL != "" && security.ValidateURL(request.URL) == nil
}

func validateBillableDownload(r *http.Request) bool {
	var request downloadRequest
	if decodeBillableRequest(r, &request) != nil || request.URL == "" || security.ValidateURL(request.URL) != nil {
		return false
	}
	return request.AudioURL == "" || security.ValidateURL(request.AudioURL) == nil
}

func validateBillableMerge(r *http.Request) bool {
	var request mergeRequest
	if decodeBillableRequest(r, &request) != nil || request.VideoURL == "" || request.AudioURL == "" ||
		security.ValidateURL(request.VideoURL) != nil || security.ValidateURL(request.AudioURL) != nil || !ffmpeg.Available() {
		return false
	}
	_, err := ffmpeg.ValidateMergeFormat(request.Format)
	return err == nil
}

func validateBillableConvert(r *http.Request) bool {
	var request convertRequest
	if decodeBillableRequest(r, &request) != nil || request.URL == "" || request.Format == "" ||
		security.ValidateURL(request.URL) != nil || !ffmpeg.Available() {
		return false
	}
	_, err := ffmpeg.ValidateConvertFormat(request.Format, request.AudioOnly)
	return err == nil
}

func decodeBillableRequest(r *http.Request, target any) error {
	rawBody, err := readAndRestoreBody(r)
	if err != nil {
		return err
	}
	return json.NewDecoder(bytes.NewReader(rawBody)).Decode(target)
}
