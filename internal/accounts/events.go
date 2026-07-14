package accounts

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// WriteUsageEvent persists a privacy-redacted account event. It is intended for
// allowed, denied, and post-charge failed billable operations.
func (s *Store) WriteUsageEvent(ctx context.Context, event UsageEvent) error {
	if err := validateUsageEvent(event); err != nil {
		return err
	}
	event.Operation = strings.ToLower(strings.TrimSpace(event.Operation))
	event = redactUsageEventTelemetry(event, s.options.TelemetryPepper)
	if err := writeUsageEvent(ctx, s.pool, event); err != nil {
		return err
	}
	return nil
}

func writeUsageEvent(ctx context.Context, db eventExecutor, event UsageEvent) error {
	return writeUsageEventExec(ctx, db, event)
}

type eventExecutor interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func writeUsageEventExec(ctx context.Context, db eventExecutor, event UsageEvent) error {
	metadata, err := json.Marshal(RedactMetadata(event.Metadata))
	if err != nil {
		return fmt.Errorf("accounts: encode usage event metadata: %w", err)
	}
	riskFlags, err := json.Marshal(normalizeRiskFlags(event.RiskFlags))
	if err != nil {
		return fmt.Errorf("accounts: encode usage event risk flags: %w", err)
	}
	_, err = db.Exec(ctx, `
		INSERT INTO usage_events (
			account_id, api_key_id, telegram_id, channel, operation, cost, outcome,
			response_status, request_id, route, ip_prefix, user_agent_hash,
			user_agent_family, origin, fetch_site, risk_flags, metadata
		) VALUES (
			NULLIF($1, '')::uuid, NULLIF($2, '')::uuid, $3, $4, $5, $6, $7,
			NULLIF($8, 0)::smallint, NULLIF($9, ''), NULLIF($10, ''),
			NULLIF($11, '')::inet, NULLIF($12, ''), NULLIF($13, ''),
			NULLIF($14, ''), NULLIF($15, ''), $16::jsonb, $17::jsonb
		)`,
		event.AccountID, event.APIKeyID, event.TelegramID, event.Channel, event.Operation, event.Cost,
		event.Outcome, event.ResponseStatus, event.RequestID, event.Route, event.IPPrefix,
		event.UserAgentHash, event.UserAgentFamily, event.Origin, event.FetchSite, riskFlags, metadata)
	if err != nil {
		return fmt.Errorf("accounts: write usage event: %w", err)
	}
	return nil
}

// WriteAuditEvent persists a redacted account lifecycle or moderation event.
func (s *Store) WriteAuditEvent(ctx context.Context, event AuditEvent) error {
	if err := writeAuditEvent(ctx, s.pool, event); err != nil {
		return err
	}
	return nil
}

func writeAuditEvent(ctx context.Context, db eventExecutor, event AuditEvent) error {
	event.ActorKind = nonemptyActorKind(event.ActorKind)
	event.Action = strings.TrimSpace(event.Action)
	if event.Action == "" || len(event.Action) > 120 || looksLikeURL(event.Action) || looksLikeSensitiveValue(event.Action) {
		return fmt.Errorf("%w: audit action", ErrTelemetryRequiredField)
	}
	if event.ActorAccountID != "" && !validUUID(event.ActorAccountID) {
		return ErrInvalidAccountID
	}
	if event.TargetAccountID != "" && !validUUID(event.TargetAccountID) {
		return ErrInvalidAccountID
	}
	if event.ActorConsoleUserID != "" && !validUUID(event.ActorConsoleUserID) {
		return ErrInvalidConsoleUserID
	}
	metadata, err := json.Marshal(RedactMetadata(event.Metadata))
	if err != nil {
		return fmt.Errorf("accounts: encode audit event metadata: %w", err)
	}
	reason := RedactAuditReason(event.Reason)
	_, err = db.Exec(ctx, `
		INSERT INTO audit_events (
			actor_account_id, actor_console_user_id, actor_kind, target_account_id,
			action, reason, metadata
		) VALUES (
			NULLIF($1, '')::uuid, NULLIF($2, '')::uuid, $3, NULLIF($4, '')::uuid,
			$5, NULLIF($6, ''), $7::jsonb
		)`, event.ActorAccountID, event.ActorConsoleUserID, event.ActorKind, event.TargetAccountID,
		event.Action, reason, metadata)
	if err != nil {
		return fmt.Errorf("accounts: write audit event: %w", err)
	}
	return nil
}

func validateUsageEvent(event UsageEvent) error {
	if event.Channel != ChannelWeb && event.Channel != ChannelAPI && event.Channel != ChannelTelegram {
		return ErrInvalidChannel
	}
	cost, err := CostForOperation(event.Operation)
	if err != nil {
		return err
	}
	// Pre-charge denials and validation failures legitimately cost zero. Any
	// non-zero event cost—and every allowed event—must use the shared policy.
	if (event.Outcome == UsageAllowed && event.Cost != cost) || (event.Cost != 0 && event.Cost != cost) {
		return ErrInvalidCost
	}
	if event.Outcome != UsageAllowed && event.Outcome != UsageDenied && event.Outcome != UsageFailed {
		return fmt.Errorf("%w: usage outcome", ErrTelemetryRequiredField)
	}
	if event.AccountID != "" && !validUUID(event.AccountID) {
		return ErrInvalidAccountID
	}
	if event.APIKeyID != "" && !validUUID(event.APIKeyID) {
		return ErrAPIKeyNotFound
	}
	if event.TelegramID != nil && *event.TelegramID <= 0 {
		return ErrInvalidTelegramID
	}
	return nil
}

func redactUsageEventTelemetry(event UsageEvent, pepper string) UsageEvent {
	event.RequestID = redactTelemetryText(event.RequestID, 128)
	event.Route = redactRoute(event.Route)
	// The caller provides an already-peppered UA fingerprint. Hash it once more
	// before persistence so a misrouted raw credential cannot be written verbatim.
	event.UserAgentHash = hashTelemetryValue(event.UserAgentHash, pepper)
	event.UserAgentFamily = normalizeStoredUserAgentFamily(event.UserAgentFamily)
	event.Origin = normalizeOrigin(event.Origin)
	event.FetchSite = normalizeFetchSite(event.FetchSite)
	event.IPPrefix = normalizeIPPrefix(event.IPPrefix)
	return event
}

func normalizeRiskFlags(flags []string) []string {
	if len(flags) == 0 {
		return []string{}
	}
	result := make([]string, 0, len(flags))
	for _, flag := range flags {
		if flag = redactTelemetryText(flag, 100); flag != "" {
			result = append(result, flag)
		}
	}
	return result
}
