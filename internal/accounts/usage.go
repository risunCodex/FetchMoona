package accounts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Consume atomically charges an active user's one UTC-day global quota.
// Channel counters are incremented only as attribution and always sum to TotalUsed.
func (s *Store) Consume(ctx context.Context, input ConsumeInput) (ConsumeResult, error) {
	input, err := ValidateConsumeInput(input)
	if err != nil {
		return ConsumeResult{}, err
	}
	tx, err := s.beginQuotaTx(ctx)
	if err != nil {
		return ConsumeResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	result, err := s.consumeTx(ctx, tx, input)
	if err != nil {
		return result, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ConsumeResult{}, fmt.Errorf("accounts: commit quota consumption: %w", err)
	}
	return result, nil
}

// ConsumeAndWriteUsage makes an allowed quota charge and its billing
// authorization event one transaction. It must run before execution: if the
// event cannot be stored, the quota increment rolls back and the caller must
// not execute the billed operation. A later handler failure is necessarily a
// separate, non-atomic outcome observation because user work may have begun.
func (s *Store) ConsumeAndWriteUsage(ctx context.Context, input ConsumeInput, event UsageEvent) (ConsumeResult, error) {
	input, err := ValidateConsumeInput(input)
	if err != nil {
		return ConsumeResult{}, err
	}
	if event.UserID != input.UserID || event.Channel != input.Channel ||
		!strings.EqualFold(event.Operation, input.Operation) || event.Outcome != UsageAllowed || event.Cost != input.Cost {
		return ConsumeResult{}, fmt.Errorf("%w: allowed billing event does not match charge", ErrTelemetryRequiredField)
	}
	if err := validateUsageEvent(event); err != nil {
		return ConsumeResult{}, err
	}
	event.Operation = strings.ToLower(strings.TrimSpace(event.Operation))
	event = redactUsageEventTelemetry(event, s.options.TelemetryPepper)
	tx, err := s.beginQuotaTx(ctx)
	if err != nil {
		return ConsumeResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	result, err := s.consumeTx(ctx, tx, input)
	if err != nil {
		return result, err
	}
	if err := writeUsageEvent(ctx, tx, event); err != nil {
		return ConsumeResult{}, fmt.Errorf("%w: %v", ErrTelemetryPersistence, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return ConsumeResult{}, fmt.Errorf("accounts: commit billed telemetry: %w", err)
	}
	return result, nil
}

// ConsumeGuest atomically charges the guest pool for a hashed, channel-scoped
// guest identity. Raw addresses or client identifiers never enter PostgreSQL.
func (s *Store) ConsumeGuest(ctx context.Context, input GuestConsumeInput) (GuestConsumeResult, error) {
	input, err := ValidateGuestConsumeInput(input)
	if err != nil {
		return GuestConsumeResult{}, err
	}
	tx, err := s.beginQuotaTx(ctx)
	if err != nil {
		return GuestConsumeResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	limit := GuestQuotaLimit
	if input.Channel == ChannelTelegram {
		limit = GuestTelegramQuota
	}
	plan := "guest"
	now := time.Now().UTC()

	var used int
	var windowStart time.Time
	err = tx.QueryRow(ctx, `
		INSERT INTO guest_usage (channel, identity_hash, used, window_start)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (channel, identity_hash) DO UPDATE SET
			used = CASE
				WHEN guest_usage.window_start + INTERVAL '6 hours' <= $4 THEN $3
				ELSE guest_usage.used + $3
			END,
			window_start = CASE
				WHEN guest_usage.window_start + INTERVAL '6 hours' <= $4 THEN $4
				ELSE guest_usage.window_start
			END,
			updated_at = now()
		WHERE guest_usage.channel = $1 AND guest_usage.identity_hash = $2
		AND (
			guest_usage.window_start + INTERVAL '6 hours' <= $4
			OR guest_usage.used + $3 <= $5
		)
		RETURNING used, window_start`,
		input.Channel, input.IdentityHash, input.Cost, now, limit).Scan(&used, &windowStart)

	resetAt := windowStart.Add(6 * time.Hour)
	if err == pgx.ErrNoRows {
		_ = tx.QueryRow(ctx, `
			SELECT used, window_start FROM guest_usage WHERE channel = $1 AND identity_hash = $2`,
			input.Channel, input.IdentityHash).Scan(&used, &windowStart)
		resetAt = windowStart.Add(6 * time.Hour)
		if resetAt.Before(time.Now().UTC()) {
			resetAt = time.Now().UTC().Add(6 * time.Hour)
		}
		return GuestConsumeResult{Allowed: false, Plan: plan, Used: used, Limit: limit, Remaining: max(0, limit-used), ResetAt: resetAt}, ErrQuotaExceeded
	}
	if err != nil {
		return GuestConsumeResult{}, fmt.Errorf("accounts: charge guest usage: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return GuestConsumeResult{}, fmt.Errorf("accounts: commit guest quota consumption: %w", err)
	}
	return GuestConsumeResult{Allowed: true, Plan: plan, Used: used, Limit: limit, Remaining: limit - used, ResetAt: resetAt}, nil
}

func (s *Store) beginQuotaTx(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, fmt.Errorf("accounts: begin quota consumption: %w", err)
	}
	if _, err := tx.Exec(ctx, `SET LOCAL TIME ZONE 'UTC'`); err != nil {
		_ = tx.Rollback(ctx)
		return nil, fmt.Errorf("accounts: set UTC quota timezone: %w", err)
	}
	return tx, nil
}

func (s *Store) consumeTx(ctx context.Context, tx pgx.Tx, input ConsumeInput) (ConsumeResult, error) {
	var status UserStatus
	var plan Plan
	if err := tx.QueryRow(ctx, `
		SELECT status, plan FROM users WHERE id = $1 FOR UPDATE`, input.UserID).Scan(&status, &plan); err != nil {
		if err == pgx.ErrNoRows {
			return ConsumeResult{}, ErrUserNotFound
		}
		return ConsumeResult{}, fmt.Errorf("accounts: lock quota user: %w", err)
	}
	if statusErr := userStatusError(status); statusErr != nil {
		return ConsumeResult{Plan: string(plan)}, statusErr
	}

	limit := ChannelLimit(plan, input.Channel)
	now := time.Now().UTC()

	var webUsed, telegramUsed, apiUsed int
	var windowStart time.Time
	err := tx.QueryRow(ctx, `
		INSERT INTO user_usage (user_id, web_used, telegram_used, api_used, window_start)
		VALUES ($1,
			CASE WHEN $2 = 'web' THEN $3 ELSE 0 END,
			CASE WHEN $2 = 'telegram' THEN $3 ELSE 0 END,
			CASE WHEN $2 = 'api' THEN $3 ELSE 0 END,
			$4)
		ON CONFLICT (user_id) DO UPDATE SET
			web_used = CASE
				WHEN user_usage.window_start + INTERVAL '6 hours' <= $4 THEN
					CASE WHEN $2 = 'web' THEN $3 ELSE 0 END
				ELSE user_usage.web_used + CASE WHEN $2 = 'web' THEN $3 ELSE 0 END
			END,
			telegram_used = CASE
				WHEN user_usage.window_start + INTERVAL '6 hours' <= $4 THEN
					CASE WHEN $2 = 'telegram' THEN $3 ELSE 0 END
				ELSE user_usage.telegram_used + CASE WHEN $2 = 'telegram' THEN $3 ELSE 0 END
			END,
			api_used = CASE
				WHEN user_usage.window_start + INTERVAL '6 hours' <= $4 THEN
					CASE WHEN $2 = 'api' THEN $3 ELSE 0 END
				ELSE user_usage.api_used + CASE WHEN $2 = 'api' THEN $3 ELSE 0 END
			END,
			window_start = CASE
				WHEN user_usage.window_start + INTERVAL '6 hours' <= $4 THEN $4
				ELSE user_usage.window_start
			END,
			updated_at = now()
		WHERE user_usage.user_id = $1
		AND (
			user_usage.window_start + INTERVAL '6 hours' <= $4
			OR (
				CASE $2
					WHEN 'web' THEN user_usage.web_used
					WHEN 'telegram' THEN user_usage.telegram_used
					WHEN 'api' THEN user_usage.api_used
				END + $3 <= $5
			)
		)
		RETURNING web_used, telegram_used, api_used, window_start`,
		input.UserID, input.Channel, input.Cost, now, limit).Scan(&webUsed, &telegramUsed, &apiUsed, &windowStart)

	var used int
	switch input.Channel {
	case ChannelWeb:
		used = webUsed
	case ChannelTelegram:
		used = telegramUsed
	case ChannelAPI:
		used = apiUsed
	}

	resetAt := windowStart.Add(6 * time.Hour)
	if err == pgx.ErrNoRows {
		// Read current usage for error response
		_ = tx.QueryRow(ctx, `
			SELECT web_used, telegram_used, api_used, window_start
			FROM user_usage WHERE user_id = $1`, input.UserID).Scan(&webUsed, &telegramUsed, &apiUsed, &windowStart)
		switch input.Channel {
		case ChannelWeb:
			used = webUsed
		case ChannelTelegram:
			used = telegramUsed
		case ChannelAPI:
			used = apiUsed
		}
		resetAt = windowStart.Add(6 * time.Hour)
		if resetAt.Before(time.Now().UTC()) {
			resetAt = time.Now().UTC().Add(6 * time.Hour)
		}
		return ConsumeResult{Allowed: false, Plan: string(plan), Used: used, Limit: limit, Remaining: max(0, limit-used), ResetAt: resetAt}, ErrQuotaExceeded
	}
	if err != nil {
		return ConsumeResult{}, fmt.Errorf("accounts: charge usage: %w", err)
	}
	return ConsumeResult{Allowed: true, Plan: string(plan), Used: used, Limit: limit, Remaining: limit - used, ResetAt: resetAt}, nil
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// GetGuestDailyUsage returns a guest identity's current 6h-window usage without charging.
func (s *Store) GetGuestDailyUsage(ctx context.Context, channel Channel, identityHash string) (GuestConsumeResult, error) {
	channel = Channel(strings.ToLower(strings.TrimSpace(string(channel))))
	if channel != ChannelWeb && channel != ChannelAPI && channel != ChannelTelegram {
		return GuestConsumeResult{}, fmt.Errorf("accounts: invalid guest channel")
	}
	identityHash = strings.ToLower(strings.TrimSpace(identityHash))
	if len(identityHash) != 64 {
		return GuestConsumeResult{}, fmt.Errorf("accounts: guest identity hash is required")
	}

	limit := GuestQuotaLimit
	if channel == ChannelTelegram {
		limit = GuestTelegramQuota
	}

	var used int
	var windowStart time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT used, window_start FROM guest_usage WHERE channel = $1 AND identity_hash = $2`,
		channel, identityHash).Scan(&used, &windowStart)
	if err == pgx.ErrNoRows {
		used = 0
		windowStart = time.Now().UTC()
	} else if err != nil {
		return GuestConsumeResult{}, fmt.Errorf("accounts: load guest usage: %w", err)
	}

	resetAt := windowStart.Add(6 * time.Hour)
	if resetAt.Before(time.Now().UTC()) {
		// Window expired — no quota used in current window
		used = 0
		resetAt = time.Now().UTC().Add(6 * time.Hour)
	}

	return GuestConsumeResult{
		Allowed:   used < limit,
		Plan:      "guest",
		Used:      used,
		Limit:     limit,
		Remaining: max(0, limit-used),
		ResetAt:   resetAt,
	}, nil
}

// GetDailyUsage returns a user's current 6h-window usage. It never
// exposes credentials, telemetry, or another user's data.
func (s *Store) GetDailyUsage(ctx context.Context, userID string) (DailyUsage, error) {
	if !validUUID(userID) {
		return DailyUsage{}, ErrInvalidUserID
	}

	user, err := scanUser(s.pool.QueryRow(ctx, `
		SELECT id, email, username, password_hash, role, plan, daily_quota_limit, status,
		       session_version, security_changed_at, created_at, updated_at
		FROM users WHERE id = $1`, userID))
	if err == pgx.ErrNoRows {
		return DailyUsage{}, ErrUserNotFound
	}
	if err != nil {
		return DailyUsage{}, fmt.Errorf("accounts: load usage user: %w", err)
	}
	if err := userStatusError(user.Status); err != nil {
		return DailyUsage{}, err
	}

	now := time.Now().UTC()
	var webUsed, apiUsed, telegramUsed int
	var windowStart time.Time
	err = s.pool.QueryRow(ctx, `
		SELECT web_used, telegram_used, api_used, window_start
		FROM user_usage WHERE user_id = $1`, userID).Scan(&webUsed, &telegramUsed, &apiUsed, &windowStart)
	if err == pgx.ErrNoRows {
		webUsed = 0
		telegramUsed = 0
		apiUsed = 0
		windowStart = now
	}

	totalUsed := webUsed + telegramUsed + apiUsed
	resetAt := windowStart.Add(6 * time.Hour)
	if resetAt.Before(now) {
		totalUsed = 0
		webUsed = 0
		telegramUsed = 0
		apiUsed = 0
		resetAt = now.Add(6 * time.Hour)
	}

	return DailyUsage{
		User:         user,
		UsageDate:    windowStart,
		TotalUsed:    totalUsed,
		WebUsed:      webUsed,
		APIUsed:      apiUsed,
		TelegramUsed: telegramUsed,
		Remaining:    max(0, int(user.DailyQuotaLimit)-totalUsed),
		ResetAt:      resetAt,
	}, nil
}

const (
	activityMinPerPage      = 1
	activityMaxPerPage      = 100
	activityDefaultPerPage  = 20
	activityMaxSearchLength = 64
)

func (s *Store) ListUsageEvents(ctx context.Context, input ListUsageEventsInput) (UsageEventPage, error) {
	if !validUUID(input.UserID) {
		return UsageEventPage{}, ErrInvalidUserID
	}
	if _, err := s.GetUser(ctx, input.UserID); err != nil {
		if err == pgx.ErrNoRows {
			return UsageEventPage{}, ErrUserNotFound
		}
		return UsageEventPage{}, fmt.Errorf("accounts: load activity owner: %w", err)
	}

	page := input.Page
	if page < 1 {
		page = 1
	}
	perPage := input.PerPage
	if perPage < activityMinPerPage {
		perPage = activityDefaultPerPage
	}
	if perPage > activityMaxPerPage {
		perPage = activityMaxPerPage
	}
	search := sanitizeActivitySearch(input.Search)

	whereClause, whereArgs := activityWhereClause(search)
	whereClause, whereArgs = buildActivityFilters(whereClause, whereArgs, input.Channel, input.From, input.To, input.Operation)

	accountIdx := len(whereArgs) + 1
	if whereClause == "" {
		whereClause = " WHERE user_id = $" + strconv.Itoa(accountIdx)
	} else {
		whereClause += " AND user_id = $" + strconv.Itoa(accountIdx)
	}
	whereArgs = append(whereArgs, input.UserID)

	countSQL := `SELECT COUNT(*) FROM usage_events ` + whereClause
	var total int
	if err := s.pool.QueryRow(ctx, countSQL, whereArgs...).Scan(&total); err != nil {
		return UsageEventPage{}, fmt.Errorf("accounts: count usage events: %w", err)
	}
	if total == 0 {
		return UsageEventPage{
			Events:  []UsageEventRecord{},
			Page:    page,
			PerPage: perPage,
			Total:   0,
			HasMore: false,
		}, nil
	}

	offset := (page - 1) * perPage
	if offset >= total {
		return UsageEventPage{
			Events:  []UsageEventRecord{},
			Page:    page,
			PerPage: perPage,
			Total:   total,
			HasMore: false,
		}, nil
	}

	listSQL := `
		SELECT id, occurred_at, channel, operation, outcome,
		       COALESCE(response_status, 0) AS response_status,
		       route, metadata
		FROM usage_events
	` + whereClause + `
		ORDER BY occurred_at DESC, id DESC
		LIMIT $` + strconv.Itoa(len(whereArgs)+1) + ` OFFSET $` + strconv.Itoa(len(whereArgs)+2)
	listArgs := append(append([]any{}, whereArgs...), perPage, offset)
	rows, err := s.pool.Query(ctx, listSQL, listArgs...)
	if err != nil {
		return UsageEventPage{}, fmt.Errorf("accounts: query usage events: %w", err)
	}
	defer rows.Close()

	records := make([]UsageEventRecord, 0, perPage)
	for rows.Next() {
		var record UsageEventRecord
		var channel, outcome string
		var routeRaw, metadataRaw *[]byte
		if err := rows.Scan(&record.ID, &record.OccurredAt, &channel, &record.Operation,
			&outcome, &record.ResponseStatus, &routeRaw, &metadataRaw); err != nil {
			return UsageEventPage{}, fmt.Errorf("accounts: scan usage event: %w", err)
		}
		record.Route = safeRoute(routeRaw)
		record.Outcome = safeOutcome(outcome)
		if metadataRaw != nil {
			record.Platform = safeMetadataPlatform(*metadataRaw)
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return UsageEventPage{}, fmt.Errorf("accounts: iterate usage events: %w", err)
	}
	// If the SQL query found no rows but offset is within range, return empty
	// results with correct pagination.
	return UsageEventPage{
		Events:  records,
		Page:    page,
		PerPage: perPage,
		Total:   total,
		HasMore: offset+perPage < total,
	}, nil
}

func sanitizeActivitySearch(value string) string {
	if value == "" {
		return ""
	}
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) > activityMaxSearchLength {
		value = value[:activityMaxSearchLength]
	}
	// Escape LIKE metacharacters so a literal search for "100%" does not
	// match every row, and "100_" does not match "1001".
	value = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
	return value
}

func activityWhereClause(search string) (string, []any) {
	if search == "" {
		return "", nil
	}
	args := []any{"%" + search + "%"}
	return " WHERE (" + strings.Join([]string{
		"operation ILIKE $1",
		"COALESCE(route, '') ILIKE $1",
		"channel ILIKE $1",
		"outcome ILIKE $1",
		"COALESCE(response_status::text, '') ILIKE $1",
	}, " OR ") + ")", args
}

// buildActivityFilters appends channel, operation, and date-range conditions
// to an existing WHERE clause. It returns the updated clause and argument slice.
func buildActivityFilters(whereClause string, whereArgs []any, channel, from, to, operation string) (string, []any) {
	if channel != "" {
		idx := len(whereArgs) + 1
		if whereClause == "" {
			whereClause = fmt.Sprintf(" WHERE channel = $%d", idx)
		} else {
			whereClause += fmt.Sprintf(" AND channel = $%d", idx)
		}
		whereArgs = append(whereArgs, channel)
	}
	if operation != "" {
		idx := len(whereArgs) + 1
		if whereClause == "" {
			whereClause = fmt.Sprintf(" WHERE operation = $%d", idx)
		} else {
			whereClause += fmt.Sprintf(" AND operation = $%d", idx)
		}
		whereArgs = append(whereArgs, operation)
	}
	if from != "" {
		idx := len(whereArgs) + 1
		t, err := time.Parse(time.RFC3339, from)
		if err != nil {
			// Try date-only format
			if t2, err2 := time.Parse("2006-01-02", from); err2 == nil {
				t = t2
			} else {
				return whereClause, whereArgs
			}
		}
		if whereClause == "" {
			whereClause = fmt.Sprintf(" WHERE occurred_at >= $%d", idx)
		} else {
			whereClause += fmt.Sprintf(" AND occurred_at >= $%d", idx)
		}
		whereArgs = append(whereArgs, t)
	}
	if to != "" {
		idx := len(whereArgs) + 1
		t, err := time.Parse(time.RFC3339, to)
		if err != nil {
			// Try date-only format; treat end-of-day for "to"
			if t2, err2 := time.Parse("2006-01-02", to); err2 == nil {
				t = t2.Add(24*time.Hour - time.Second)
			} else {
				return whereClause, whereArgs
			}
		}
		if whereClause == "" {
			whereClause = fmt.Sprintf(" WHERE occurred_at <= $%d", idx)
		} else {
			whereClause += fmt.Sprintf(" AND occurred_at <= $%d", idx)
		}
		whereArgs = append(whereArgs, t)
	}
	return whereClause, whereArgs
}

func safeRoute(route *[]byte) string {
	if route == nil {
		return ""
	}
	s := string(*route)
	if len(s) > 128 || strings.Contains(s, "?") {
		s = s[:128]
		if idx := strings.Index(s, "?"); idx > 0 {
			s = s[:idx]
		}
	}
	return s
}

func safeOutcome(outcome string) UsageOutcome {
	outcome = strings.ToLower(strings.TrimSpace(outcome))
	switch outcome {
	case "allowed":
		return UsageAllowed
	case "denied":
		return UsageDenied
	default:
		return ""
	}
}

func safeMetadataPlatform(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var metadata map[string]any
	if err := json.Unmarshal(raw, &metadata); err != nil {
		return ""
	}
	value, ok := metadata["platform"].(string)
	if !ok {
		return ""
	}
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) > 32 {
		return ""
	}
	for _, c := range value {
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return ""
		}
	}
	return value
}

// WriteUsageEvent persists a privacy-redacted user event. It is intended for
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
			user_id, api_key_id, telegram_id, channel, operation, cost, outcome,
			response_status, request_id, route, ip_prefix, user_agent_hash,
			user_agent_family, origin, fetch_site, risk_flags, metadata
		) VALUES (
			NULLIF($1, '')::uuid, NULLIF($2, '')::uuid, $3, $4, $5, $6, $7,
			NULLIF($8, 0)::smallint, NULLIF($9, ''), NULLIF($10, ''),
			NULLIF($11, '')::inet, NULLIF($12, ''), NULLIF($13, ''),
			NULLIF($14, ''), NULLIF($15, ''), $16::jsonb, $17::jsonb
		)`,
		event.UserID, event.APIKeyID, event.TelegramID, event.Channel, event.Operation, event.Cost,
		event.Outcome, event.ResponseStatus, event.RequestID, event.Route, event.IPPrefix,
		event.UserAgentHash, event.UserAgentFamily, event.Origin, event.FetchSite, riskFlags, metadata)
	if err != nil {
		return fmt.Errorf("accounts: write usage event: %w", err)
	}
	return nil
}

// WriteAuditEvent persists a redacted user lifecycle or moderation event.
func (s *Store) WriteAuditEvent(ctx context.Context, event AuditEvent) error {
	if err := writeAuditEvent(ctx, s.pool, event); err != nil {
		return err
	}
	return nil
}

func writeAuditEvent(ctx context.Context, db eventExecutor, event AuditEvent) error {
	event.ActorKind = nonemptyActorKind(event.ActorKind)
	event.Action = strings.TrimSpace(event.Action)
	if !validAuditAction(event.Action) {
		return fmt.Errorf("%w: audit action", ErrTelemetryRequiredField)
	}
	if event.ActorUserID != "" && !validUUID(event.ActorUserID) {
		return ErrInvalidUserID
	}
	if event.TargetUserID != "" && !validUUID(event.TargetUserID) {
		return ErrInvalidUserID
	}
	metadata, err := json.Marshal(RedactMetadata(event.Metadata))
	if err != nil {
		return fmt.Errorf("accounts: encode audit event metadata: %w", err)
	}
	reason := RedactAuditReason(event.Reason)
	_, err = db.Exec(ctx, `
		INSERT INTO audit_events (
			actor_user_id, actor_kind, target_user_id,
			action, reason, metadata
		) VALUES (
			NULLIF($1, '')::uuid, $2, NULLIF($3, '')::uuid,
			$4, NULLIF($5, ''), $6::jsonb
		)`, event.ActorUserID, event.ActorKind, event.TargetUserID,
		event.Action, reason, metadata)
	if err != nil {
		return fmt.Errorf("accounts: write audit event: %w", err)
	}
	return nil
}

func validAuditAction(action string) bool {
	if action == "" || len(action) > 120 || action[0] == '.' || action[len(action)-1] == '.' {
		return false
	}
	previousDot := false
	for _, char := range action {
		if char == '.' {
			if previousDot {
				return false
			}
			previousDot = true
			continue
		}
		previousDot = false
		if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '_' {
			return false
		}
	}
	return true
}

func validateUsageEvent(event UsageEvent) error {
	if event.Channel != ChannelWeb && event.Channel != ChannelAPI && event.Channel != ChannelTelegram {
		return ErrInvalidChannel
	}
	if event.APIKeyID != "" && !validUUID(event.APIKeyID) {
		return ErrAPIKeyNotFound
	}
	cost, err := CostForOperation(event.Operation)
	if err != nil {
		return err
	}
	if (event.Outcome == UsageAllowed && event.Cost != cost) || (event.Cost != 0 && event.Cost != cost) {
		return ErrInvalidCost
	}
	if event.Outcome != UsageAllowed && event.Outcome != UsageDenied && event.Outcome != UsageFailed {
		return fmt.Errorf("%w: usage outcome", ErrTelemetryRequiredField)
	}
	if event.UserID != "" && !validUUID(event.UserID) {
		return ErrInvalidUserID
	}
	if event.TelegramID != nil && *event.TelegramID <= 0 {
		return ErrInvalidTelegramID
	}
	return nil
}

func redactUsageEventTelemetry(event UsageEvent, pepper string) UsageEvent {
	event.RequestID = redactTelemetryText(event.RequestID, 128)
	event.Route = redactRoute(event.Route)
	event.UserAgentHash = hashTelemetryValue(event.UserAgentHash, pepper)
	// Clear UserAgentFamily if it appears to be a credential rather than a real user agent family
	if event.UserAgentFamily != "" && (containsHexCredential(event.UserAgentFamily) || containsBase64Secret(event.UserAgentFamily) || containsLinkCode(event.UserAgentFamily)) {
		event.UserAgentFamily = ""
	} else {
		event.UserAgentFamily = normalizeStoredUserAgentFamily(event.UserAgentFamily)
	}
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
		flag = redactTelemetryText(flag, 100)
		if flag != "" && !isCredentialValue(flag) {
			result = append(result, flag)
		}
	}
	return result
}

func isCredentialValue(value string) bool {
	return containsHexCredential(value) || containsBase64Secret(value) || containsLinkCode(value)
}

var sensitiveMetadataFragments = []string{
	"authorization", "cookie", "credential", "hmac", "nonce", "opaque", "link", "password", "secret", "signature", "token", "url", "uri", "api",
}

// RedactMetadata returns a recursive copy without values which could contain
// credentials, internal HMAC material, or full source/CDN URLs.
func RedactMetadata(metadata map[string]any) map[string]any {
	if metadata == nil {
		return map[string]any{}
	}
	result := make(map[string]any, len(metadata))
	for k, v := range metadata {
		if sensitiveMetadataKey(k) {
			continue
		}
		redacted, ok := redactMetadataValue(v)
		if ok {
			result[k] = redacted
		}
	}
	return result
}

func sensitiveMetadataKey(key string) bool {
	key = strings.ToLower(key)
	for _, fragment := range sensitiveMetadataFragments {
		if strings.Contains(key, fragment) {
			return true
		}
	}
	return false
}

func redactMetadataValue(value any) (any, bool) {
	switch val := value.(type) {
	case string:
		if looksLikeURL(val) || looksLikeSensitiveValue(val) {
			return nil, false
		}
		return val, true
	case map[string]any:
		return RedactMetadata(val), true
	case []any:
		result := make([]any, 0, len(val))
		for _, item := range val {
			if r, ok := redactMetadataValue(item); ok {
				result = append(result, r)
			}
		}
		return result, len(result) > 0
	default:
		return val, true
	}
}

// RedactAuditReason preserves ordinary operator context while removing any
// free-form value that resembles a credential, authorization value, or URL.
func RedactAuditReason(reason string) string {
	if reason == "" {
		return ""
	}
	if looksLikeURL(reason) || looksLikeSensitiveValue(reason) {
		return "[redacted]"
	}
	return reason
}

func looksLikeURL(value string) bool {
	return strings.Contains(value, "://") || strings.HasPrefix(value, "/")
}

func looksLikeSensitiveValue(value string) bool {
	if len(value) >= 32 {
		_, err := netip.ParseAddr(value)
		if err == nil {
			return true
		}
		if containsHexCredential(value) || containsLinkCode(value) {
			return true
		}
	}
	if len(value) > 0 && containsSensitiveLabel(value) {
		return true
	}
	return strings.ContainsAny(value, ".:/\\")
}

func containsSensitiveLabel(value string) bool {
	lower := strings.ToLower(value)
	for _, word := range []string{"password", "secret", "token", "key", "api", "hmac"} {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

func containsBase64Secret(value string) bool {
	if len(value) >= 44 {
		hasEquals := strings.Contains(value, "=")
		if !hasEquals {
			return false
		}
		for _, c := range value {
			if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/=", c) {
				return false
			}
		}
		return true
	}
	return false
}

func containsHexCredential(value string) bool {
	if len(value) == 64 {
		_, err := hex.DecodeString(value)
		return err == nil
	}
	return false
}

func containsLinkCode(value string) bool {
	return len(value) >= 3 && strings.Count(value, "-") >= 3
}

func redactTelemetryText(value string, maximum int) string {
	if len(value) > maximum {
		value = value[:maximum]
	}
	return value
}

func redactRoute(route string) string {
	if strings.Contains(route, "?") {
		route, _, _ = strings.Cut(route, "?")
	}
	if len(route) > 128 {
		route = route[:128]
	}
	return route
}

func hashTelemetryValue(value, pepper string) string {
	h := sha256.Sum256([]byte(value + pepper))
	return hex.EncodeToString(h[:])
}

func normalizeStoredUserAgentFamily(value string) string {
	if value == "" {
		return ""
	}
	return strings.ToLower(value)
}

func normalizeIPPrefix(value string) string {
	ip, err := netip.ParseAddr(value)
	if err != nil {
		return ""
	}
	if ip.Is4() {
		b := ip.As4()
		return netip.AddrFrom4([4]byte{b[0], b[1], b[2], 0}).String() + "/24"
	}
	if ip.Is6() {
		b := ip.As16()
		return netip.AddrFrom16([16]byte{b[0], b[1], b[2], b[3], b[4], b[5], b[6], 0, 0, 0, 0, 0, 0, 0, 0, 0}).String() + "/56"
	}
	return ""
}

func NormalizeTelemetry(address netip.Addr, userAgent, origin, fetchSite, pepper string) Telemetry {
	return Telemetry{
		IPPrefix:        normalizeIPPrefix(address.String()),
		UserAgentHash:   hashTelemetryValue(userAgent, pepper),
		UserAgentFamily: normalizeStoredUserAgentFamily(userAgent),
		Origin:          normalizeOrigin(origin),
		FetchSite:       normalizeFetchSite(fetchSite),
	}
}

func normalizeUserAgentFamily(userAgent string) string {
	userAgent = strings.ToLower(userAgent)
	if strings.Contains(userAgent, "chrome") {
		return "chrome"
	}
	if strings.Contains(userAgent, "firefox") {
		return "firefox"
	}
	if strings.Contains(userAgent, "safari") && !strings.Contains(userAgent, "chrome") {
		return "safari"
	}
	return strings.SplitN(userAgent, "/", 2)[0]
}

func normalizeOrigin(origin string) string {
	origin = strings.TrimSpace(origin)
	if origin == "" || strings.EqualFold(origin, "null") {
		return ""
	}
	// Strip path/query and canonicalize scheme+host+port only
	if u, err := url.Parse(origin); err == nil {
		u.Path = ""
		u.RawQuery = ""
		u.Fragment = ""
		u.User = nil
		return strings.ToLower(u.String())
	}
	return strings.ToLower(origin)
}

func normalizeFetchSite(fetchSite string) string {
	fetchSite = strings.TrimSpace(fetchSite)
	switch strings.ToLower(fetchSite) {
	case "", "none":
		return ""
	case "same-origin", "same-site", "cross-site":
		return fetchSite
	default:
		return ""
	}
}
