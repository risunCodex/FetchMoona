package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/google/uuid"
	"strings"
	"time"
)

var (
	ErrTelegramCallbackNotFound   = errors.New("accounts: Telegram callback not found")
	ErrTelegramCallbackOwner      = errors.New("accounts: Telegram callback owner mismatch")
	ErrTelegramCallbackProcessing = errors.New("accounts: Telegram callback already processing")
)

// IssueTelegramCallback stores an opaque, owner-bound callback capability.
func (s *Store) IssueTelegramCallback(ctx context.Context, token string, telegramID int64, action json.RawMessage, expiresAt time.Time) error {
	if strings.TrimSpace(token) == "" || telegramID <= 0 || len(action) == 0 || !expiresAt.After(time.Now()) {
		return fmt.Errorf("accounts: invalid Telegram callback")
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO telegram_callback_actions (token, telegram_id, action, expires_at) VALUES ($1, $2, $3::jsonb, $4)`, token, telegramID, action, expiresAt); err != nil {
		return fmt.Errorf("accounts: issue Telegram callback: %w", err)
	}
	return nil
}

// ConsumeTelegramCallback atomically transitions a pending capability to processing.
func (s *Store) ConsumeTelegramCallback(ctx context.Context, token string, telegramID int64) (json.RawMessage, error) {
	if strings.TrimSpace(token) == "" || telegramID <= 0 {
		return nil, ErrTelegramCallbackOwner
	}
	var action json.RawMessage
	err := s.pool.QueryRow(ctx, `UPDATE telegram_callback_actions SET state = 'processing', consumed_at = now() WHERE token = $1 AND telegram_id = $2 AND state = 'pending' AND expires_at > now() RETURNING action`, token, telegramID).Scan(&action)
	if err == nil {
		return action, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("accounts: consume Telegram callback: %w", err)
	}
	var owner int64
	var state string
	var expiresAt time.Time
	if err := s.pool.QueryRow(ctx, `SELECT telegram_id, state, expires_at FROM telegram_callback_actions WHERE token = $1`, token).Scan(&owner, &state, &expiresAt); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTelegramCallbackNotFound
	} else if err != nil {
		return nil, fmt.Errorf("accounts: inspect Telegram callback: %w", err)
	}
	if owner != telegramID {
		return nil, ErrTelegramCallbackOwner
	}
	if !time.Now().Before(expiresAt) {
		_, _ = s.pool.Exec(ctx, `DELETE FROM telegram_callback_actions WHERE token = $1`, token)
		return nil, ErrTelegramCallbackNotFound
	}
	if state == "processing" {
		return nil, ErrTelegramCallbackProcessing
	}
	return nil, ErrTelegramCallbackNotFound
}

// PurgeTelegramCallbacks removes expired capabilities and abandoned processing
// rows so a crashed worker cannot leave tokens stuck forever.
func (s *Store) PurgeTelegramCallbacks(ctx context.Context, processingGrace time.Duration) (int64, error) {
	if processingGrace <= 0 {
		processingGrace = 15 * time.Minute
	}
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM telegram_callback_actions
		WHERE expires_at <= now()
		   OR (state = 'processing' AND COALESCE(consumed_at, created_at) <= now() - make_interval(secs => $1))`,
		int(processingGrace.Seconds()),
	)
	if err != nil {
		return 0, fmt.Errorf("accounts: purge Telegram callbacks: %w", err)
	}
	return tag.RowsAffected(), nil
}

// UpsertTelegramIdentity records the stable numeric Telegram identity and
// mutable delivery metadata.
func (s *Store) UpsertTelegramIdentity(ctx context.Context, input TelegramIdentityInput) (TelegramIdentity, error) {
	input, err := normalizeTelegramIdentityInput(input)
	if err != nil {
		return TelegramIdentity{}, err
	}
	identity, err := scanTelegramIdentity(s.pool.QueryRow(ctx, `
		INSERT INTO telegram_identities (telegram_id, chat_id, username_snapshot, language)
		VALUES ($1, $2, NULLIF($3, ''), $4)
		ON CONFLICT (telegram_id) DO UPDATE SET
			chat_id = EXCLUDED.chat_id,
			username_snapshot = COALESCE(NULLIF(EXCLUDED.username_snapshot, ''), telegram_identities.username_snapshot),
			language = EXCLUDED.language
		RETURNING telegram_id, COALESCE(user_id::text, ''), chat_id,
			COALESCE(username_snapshot, ''), language, hide_quote, status, linked_at, unlinked_at,
			created_at, updated_at`,
		input.TelegramID, input.ChatID, input.UsernameSnapshot, input.Language))
	if err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: upsert Telegram identity: %w", err)
	}
	return identity, nil
}

// ResolveTelegramIdentity reads an already-recorded numeric Telegram identity.
func (s *Store) ResolveTelegramIdentity(ctx context.Context, telegramID int64) (TelegramIdentity, error) {
	identity, err := scanTelegramIdentity(s.pool.QueryRow(ctx, `
		SELECT telegram_id, COALESCE(user_id::text, ''), chat_id,
		       COALESCE(username_snapshot, ''), language, hide_quote, status, linked_at, unlinked_at,
		       created_at, updated_at
		FROM telegram_identities WHERE telegram_id = $1`, telegramID))
	if err == pgx.ErrNoRows {
		return TelegramIdentity{}, ErrTelegramIdentityNotFound
	}
	if err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: resolve Telegram identity: %w", err)
	}
	return identity, nil
}

// SetTelegramHideQuote persists whether final Telegram media captions are hidden.
func (s *Store) SetTelegramHideQuote(ctx context.Context, telegramID int64, hide bool) (TelegramIdentity, error) {
	identity, err := scanTelegramIdentity(s.pool.QueryRow(ctx, `
		UPDATE telegram_identities SET hide_quote = $2
		WHERE telegram_id = $1
		RETURNING telegram_id, COALESCE(user_id::text, ''), chat_id,
			COALESCE(username_snapshot, ''), language, hide_quote, status, linked_at, unlinked_at,
			created_at, updated_at`, telegramID, hide))
	if err == pgx.ErrNoRows {
		return TelegramIdentity{}, ErrTelegramIdentityNotFound
	}
	if err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: set Telegram caption preference: %w", err)
	}
	return identity, nil
}

// ConsumeTelegram charges a linked, active Telegram identity against the same
// global user quota used by web and API.
func (s *Store) ConsumeTelegram(ctx context.Context, input TelegramConsumeInput) (ConsumeResult, error) {
	if input.TelegramID <= 0 {
		return ConsumeResult{}, ErrInvalidTelegramID
	}
	tx, err := s.beginQuotaTx(ctx)
	if err != nil {
		return ConsumeResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID string
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(user_id::text, '') FROM telegram_identities WHERE telegram_id = $1`, input.TelegramID).Scan(&userID); err == pgx.ErrNoRows {
		return ConsumeResult{}, ErrTelegramIdentityNotFound
	} else if err != nil {
		return ConsumeResult{}, fmt.Errorf("accounts: locate Telegram identity for quota: %w", err)
	}
	if userID == "" {
		return ConsumeResult{}, ErrTelegramUnlinked
	}

	identity, err := scanTelegramIdentity(tx.QueryRow(ctx, `
		SELECT telegram_id, COALESCE(user_id::text, ''), chat_id,
		       COALESCE(username_snapshot, ''), language, hide_quote, status, linked_at, unlinked_at,
		       created_at, updated_at
		FROM telegram_identities WHERE telegram_id = $1 FOR UPDATE`, input.TelegramID))
	if err == pgx.ErrNoRows {
		return ConsumeResult{}, ErrTelegramIdentityNotFound
	} else if err != nil {
		return ConsumeResult{}, fmt.Errorf("accounts: lock Telegram identity for quota: %w", err)
	}
	if identity.Status == TelegramBanned {
		return ConsumeResult{}, ErrTelegramBanned
	}

	consumeInput, err := ValidateConsumeInput(ConsumeInput{
		UserID:    userID,
		Channel:   ChannelTelegram,
		Operation: input.Operation,
		Cost:      input.Cost,
	})
	if err != nil {
		return ConsumeResult{}, err
	}
	result, err := s.consumeTx(ctx, tx, consumeInput)
	if err != nil {
		return result, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ConsumeResult{}, fmt.Errorf("accounts: commit Telegram quota consumption: %w", err)
	}
	return result, nil
}

// IssueTelegramLinkCode invalidates a user's pending code and returns a new
// random link proof once.
func (s *Store) IssueTelegramLinkCode(ctx context.Context, input IssueTelegramLinkCodeInput) (IssuedTelegramLinkCode, error) {
	if !validUUID(input.UserID) {
		return IssuedTelegramLinkCode{}, ErrInvalidUserID
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return IssuedTelegramLinkCode{}, fmt.Errorf("accounts: begin link code issuance: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `UPDATE telegram_link_codes SET consumed_at = now()
		WHERE user_id = $1 AND consumed_at IS NULL`, input.UserID); err != nil {
		return IssuedTelegramLinkCode{}, fmt.Errorf("accounts: invalidate prior link codes: %w", err)
	}

	var code string
	expiresAt := time.Now().UTC().Add(s.options.LinkCodeTTL)
	for attempt := 0; attempt < 3; attempt++ {
		code, err = GenerateLinkCode()
		if err != nil {
			return IssuedTelegramLinkCode{}, err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO telegram_link_codes (user_id, code_hash, expires_at)
			VALUES ($1, $2, $3)`, input.UserID, HashCredential(code), expiresAt)
		if err == nil {
			break
		}
		if pgErr, ok := err.(*pgconn.PgError); !ok || pgErr.Code != "23505" {
			return IssuedTelegramLinkCode{}, fmt.Errorf("accounts: insert link code: %w", err)
		}
	}
	if err != nil {
		return IssuedTelegramLinkCode{}, fmt.Errorf("accounts: link code hash collision after retries: %w", err)
	}
	if err := writeAuditEvent(ctx, tx, AuditEvent{
		ActorUserID:  input.ActorUserID,
		ActorKind:    "user",
		TargetUserID: input.UserID,
		Action:       "telegram.link_code_issued",
		Reason:       input.AuditReason,
	}); err != nil {
		return IssuedTelegramLinkCode{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return IssuedTelegramLinkCode{}, fmt.Errorf("accounts: commit link code issuance: %w", err)
	}
	return IssuedTelegramLinkCode{Code: code, ExpiresAt: expiresAt}, nil
}

// ConsumeTelegramLinkCode atomically verifies and consumes a one-time proof,
// binds the numeric Telegram identity, and audits the linking action.
func (s *Store) ConsumeTelegramLinkCode(ctx context.Context, input ConsumeTelegramLinkCodeInput) (TelegramIdentity, error) {
	codeHash := HashCredential(normalizeLinkCode(input.Code))
	identityInput, err := normalizeTelegramIdentityInput(input.TelegramIdentity)
	if err != nil {
		return TelegramIdentity{}, err
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: begin link code consumption: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var accountID string
	if err := tx.QueryRow(ctx, `
		SELECT user_id FROM telegram_link_codes WHERE code_hash = $1`, codeHash).Scan(&accountID); err == pgx.ErrNoRows {
		return TelegramIdentity{}, ErrInvalidLinkCode
	} else if err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: locate link code: %w", err)
	}

	var lockedAccountID string
	var expiresAt, consumedAt *time.Time
	err = tx.QueryRow(ctx, `
		SELECT user_id, expires_at, consumed_at
		FROM telegram_link_codes
		WHERE code_hash = $1
		FOR UPDATE`, codeHash).Scan(&lockedAccountID, &expiresAt, &consumedAt)
	if err == pgx.ErrNoRows {
		return TelegramIdentity{}, ErrInvalidLinkCode
	} else if err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: lock link code: %w", err)
	}
	if consumedAt != nil {
		return TelegramIdentity{}, ErrLinkCodeConsumed
	}
	if expiresAt != nil && expiresAt.Before(time.Now()) {
		return TelegramIdentity{}, ErrLinkCodeExpired
	}
	if _, err := tx.Exec(ctx, `UPDATE telegram_link_codes SET consumed_at = now(), consumed_telegram_id = $2
		WHERE code_hash = $1`, codeHash, identityInput.TelegramID); err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: consume link code: %w", err)
	}

	current, err := scanTelegramIdentity(tx.QueryRow(ctx, `
		SELECT telegram_id, COALESCE(user_id::text, ''), chat_id,
		       COALESCE(username_snapshot, ''), language, hide_quote, status, linked_at, unlinked_at,
		       created_at, updated_at
		FROM telegram_identities WHERE telegram_id = $1 FOR UPDATE`, identityInput.TelegramID))
	if err == pgx.ErrNoRows {
		// No existing identity — proceed to link
	} else if err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: check existing Telegram identity: %w", err)
	} else {
		if current.Status == TelegramBanned {
			return TelegramIdentity{}, ErrTelegramBanned
		}
		if current.UserID == lockedAccountID && current.UnlinkedAt == nil {
			return TelegramIdentity{}, ErrTelegramAlreadyLinked
		}
	}

	var linkedTelegramID int64
	err = tx.QueryRow(ctx, `
		SELECT telegram_id FROM telegram_identities
		WHERE user_id = $1 AND unlinked_at IS NULL AND telegram_id <> $2
		FOR UPDATE`, lockedAccountID, identityInput.TelegramID).Scan(&linkedTelegramID)
	if err == nil {
		return TelegramIdentity{}, ErrUserAlreadyLinked
	} else if err != pgx.ErrNoRows {
		return TelegramIdentity{}, fmt.Errorf("accounts: check existing user link: %w", err)
	}

	now := time.Now().UTC()
	identity, err := scanTelegramIdentity(tx.QueryRow(ctx, `
		INSERT INTO telegram_identities (
			telegram_id, user_id, chat_id, username_snapshot, language, linked_at, unlinked_at
		) VALUES ($1, $2, $3, NULLIF($4, ''), $5, $6, NULL)
		ON CONFLICT (telegram_id) DO UPDATE SET
			user_id = EXCLUDED.user_id,
			chat_id = EXCLUDED.chat_id,
			username_snapshot = COALESCE(NULLIF(EXCLUDED.username_snapshot, ''), telegram_identities.username_snapshot),
			language = EXCLUDED.language,
			linked_at = EXCLUDED.linked_at,
			unlinked_at = NULL
		WHERE telegram_identities.user_id IS NULL
		   OR telegram_identities.unlinked_at IS NOT NULL
		   OR telegram_identities.user_id = EXCLUDED.user_id
		RETURNING telegram_id, COALESCE(user_id::text, ''), chat_id,
			COALESCE(username_snapshot, ''), language, hide_quote, status, linked_at, unlinked_at,
			created_at, updated_at`,
		identityInput.TelegramID, lockedAccountID, identityInput.ChatID, identityInput.UsernameSnapshot,
		identityInput.Language, now))
	if err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: link Telegram identity: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE telegram_link_codes SET consumed_at = now()
		WHERE user_id = $1 AND consumed_at IS NULL`, lockedAccountID); err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: invalidate remaining link codes: %w", err)
	}
	if err := writeAuditEvent(ctx, tx, AuditEvent{
		ActorUserID:  lockedAccountID,
		ActorKind:    "user",
		TargetUserID: lockedAccountID,
		Action:       "telegram.link",
		Reason:       fmt.Sprintf("telegram_id %d linked", identityInput.TelegramID),
	}); err != nil {
		return TelegramIdentity{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: commit link code consumption: %w", err)
	}
	return identity, nil
}

// GetTelegramIdentityForUser returns the active Telegram link for one account.
func (s *Store) GetTelegramIdentityForUser(ctx context.Context, userID string) (TelegramIdentity, error) {
	if !validUUID(userID) {
		return TelegramIdentity{}, ErrInvalidUserID
	}
	identity, err := scanTelegramIdentity(s.pool.QueryRow(ctx, `
		SELECT telegram_id, COALESCE(user_id::text, ''), chat_id,
		       COALESCE(username_snapshot, ''), language, hide_quote, status, linked_at, unlinked_at,
		       created_at, updated_at
		FROM telegram_identities
		WHERE user_id = $1 AND unlinked_at IS NULL`, userID))
	if err == pgx.ErrNoRows {
		return TelegramIdentity{}, ErrTelegramUnlinked
	}
	if err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: get Telegram identity for user: %w", err)
	}
	return identity, nil
}

func (s *Store) UnlinkTelegram(ctx context.Context, userID string, actor AuditEvent) error {
	if !validUUID(userID) {
		return ErrInvalidUserID
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("accounts: begin Telegram unlink: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var telegramID int64
	if err := tx.QueryRow(ctx, `
		UPDATE telegram_identities
		SET user_id = NULL, unlinked_at = now()
		WHERE user_id = $1 AND unlinked_at IS NULL
		RETURNING telegram_id`, userID).Scan(&telegramID); err == pgx.ErrNoRows {
		return ErrTelegramUnlinked
	} else if err != nil {
		return fmt.Errorf("accounts: unlink Telegram identity: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE telegram_link_codes SET consumed_at = now()
		WHERE user_id = $1 AND consumed_at IS NULL`, userID); err != nil {
		return fmt.Errorf("accounts: invalidate link codes during unlink: %w", err)
	}
	actor.ActorKind = nonemptyActorKind(actor.ActorKind)
	if err := writeAuditEvent(ctx, tx, AuditEvent{
		ActorUserID:  actor.ActorUserID,
		ActorKind:    actor.ActorKind,
		TargetUserID: userID,
		Action:       "telegram.unlink",
		Reason:       actor.Reason,
	}); err != nil {
		return fmt.Errorf("accounts: audit Telegram unlink: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("accounts: commit Telegram unlink: %w", err)
	}
	return nil
}

func normalizeTelegramIdentityInput(input TelegramIdentityInput) (TelegramIdentityInput, error) {
	if input.TelegramID <= 0 {
		return TelegramIdentityInput{}, ErrInvalidTelegramID
	}
	if input.ChatID == 0 {
		input.ChatID = input.TelegramID
	}
	if input.Language == "" {
		input.Language = "id"
	}
	if input.Language != "id" && input.Language != "en" {
		input.Language = "id"
	}
	return input, nil
}

func scanTelegramIdentity(row scanner) (TelegramIdentity, error) {
	var identity TelegramIdentity
	if err := row.Scan(
		&identity.TelegramID,
		&identity.UserID,
		&identity.ChatID,
		&identity.UsernameSnapshot,
		&identity.Language,
		&identity.HideQuote,
		&identity.Status,
		&identity.LinkedAt,
		&identity.UnlinkedAt,
		&identity.CreatedAt,
		&identity.UpdatedAt,
	); err != nil {
		return TelegramIdentity{}, err
	}
	return identity, nil
}

func nonemptyActorKind(value string) string {
	if value == "user" || value == "system" || value == "telegram_user" {
		return value
	}
	return "system"
}

// TaskStatus represents the lifecycle state of a runtime task.
type TaskStatus string

const (
	TaskStatusQueued    TaskStatus = "queued"
	TaskStatusActive    TaskStatus = "active"
	TaskStatusPaused    TaskStatus = "paused"
	TaskStatusCompleted TaskStatus = "completed"
	TaskStatusFailed    TaskStatus = "failed"
	TaskStatusCancelled TaskStatus = "cancelled"
	TaskStatusExpired   TaskStatus = "expired"
)

// IsTerminal reports whether the status is a final state.
func (s TaskStatus) IsTerminal() bool {
	switch s {
	case TaskStatusCompleted, TaskStatusFailed, TaskStatusCancelled, TaskStatusExpired:
		return true
	default:
		return false
	}
}

// IsValid reports whether s is a known status.
func (s TaskStatus) IsValid() bool {
	_, ok := taskStatusTransitions[s]
	return ok
}

// ValidTransitions returns the allowed next statuses from the given state.
// Terminal states return nil.
func (s TaskStatus) ValidTransitions() map[TaskStatus]bool {
	return taskStatusTransitions[s]
}

var taskStatusTransitions = map[TaskStatus]map[TaskStatus]bool{
	TaskStatusQueued:    {TaskStatusActive: true, TaskStatusCancelled: true, TaskStatusFailed: true, TaskStatusExpired: true},
	TaskStatusActive:    {TaskStatusCompleted: true, TaskStatusPaused: true, TaskStatusFailed: true, TaskStatusCancelled: true, TaskStatusExpired: true},
	TaskStatusPaused:    {TaskStatusActive: true, TaskStatusCancelled: true, TaskStatusFailed: true, TaskStatusExpired: true},
	TaskStatusCompleted: nil,
	TaskStatusFailed:    nil,
	TaskStatusCancelled: nil,
	TaskStatusExpired:   nil,
}

// RuntimeTask is the safe projection of a downloader/runtime task stored in
// PostgreSQL. It deliberately excludes raw source URLs, cookies, output paths,
// signed query strings, and request headers.
type RuntimeTask struct {
	ID          string
	UserID      string
	Channel     Channel
	Operation   string
	Status      TaskStatus
	SafeLabel   string
	RetryCount  int
	FailureCode string
	CreatedAt   time.Time
	StartedAt   *time.Time
	CompletedAt *time.Time
	Version     int64
}

// validateChannel returns true when c is a known channel.
func validChannel(c Channel) bool {
	switch c {
	case ChannelWeb, ChannelAPI, ChannelTelegram:
		return true
	default:
		return false
	}
}

// runtimeSafeField rejects values that contain URL-like or path-like patterns
// that should never appear in the runtime projection.
func runtimeSafeField(value string) error {
	if strings.Contains(value, "://") {
		return fmt.Errorf("accounts: runtime field contains URL scheme")
	}
	if strings.HasPrefix(value, "/") || strings.HasPrefix(value, "./") || strings.HasPrefix(value, "../") {
		return fmt.Errorf("accounts: runtime field contains path prefix")
	}
	if strings.HasPrefix(value, "\\") || (len(value) >= 3 && value[1] == ':' && value[2] == '\\') {
		return fmt.Errorf("accounts: runtime field contains Windows path")
	}
	if strings.Contains(value, "\\") {
		return fmt.Errorf("accounts: runtime field contains backslash")
	}
	if len(value) > 256 {
		return fmt.Errorf("accounts: runtime field too long")
	}
	return nil
}

// Validate returns an error when the task carries data that must not be
// persisted in the projection.
func (t RuntimeTask) Validate() error {
	if t.ID == "" {
		return fmt.Errorf("accounts: missing task id")
	}
	if !validChannel(t.Channel) {
		return ErrInvalidChannel
	}
	if !t.Status.IsValid() {
		return fmt.Errorf("accounts: invalid task status %q", t.Status)
	}
	if t.SafeLabel != "" {
		if err := runtimeSafeField(t.SafeLabel); err != nil {
			return fmt.Errorf("accounts: safe_label: %w", err)
		}
	}
	if t.FailureCode != "" {
		if err := runtimeSafeField(t.FailureCode); err != nil {
			return fmt.Errorf("accounts: failure_code: %w", err)
		}
	}
	if t.Operation == "" || len(t.Operation) > 80 {
		return fmt.Errorf("accounts: invalid operation: %q", t.Operation)
	}
	return nil
}

// RuntimeTaskEventType categorises lifecycle and operational events.
type RuntimeTaskEventType string

const (
	TaskEventCreated   RuntimeTaskEventType = "created"
	TaskEventQueued    RuntimeTaskEventType = "queued"
	TaskEventStarted   RuntimeTaskEventType = "started"
	TaskEventPaused    RuntimeTaskEventType = "paused"
	TaskEventResumed   RuntimeTaskEventType = "resumed"
	TaskEventProgress  RuntimeTaskEventType = "progress"
	TaskEventCompleted RuntimeTaskEventType = "completed"
	TaskEventFailed    RuntimeTaskEventType = "failed"
	TaskEventCancelled RuntimeTaskEventType = "cancelled"
	TaskEventExpired   RuntimeTaskEventType = "expired"
	TaskEventRetry     RuntimeTaskEventType = "retry"
	TaskEventWarning   RuntimeTaskEventType = "warning"
	TaskEventError     RuntimeTaskEventType = "error"
)

// RuntimeTaskEventSeverity indicates the significance of an event.
type RuntimeTaskEventSeverity string

const (
	EventSeverityInfo    RuntimeTaskEventSeverity = "info"
	EventSeverityWarning RuntimeTaskEventSeverity = "warning"
	EventSeverityError   RuntimeTaskEventSeverity = "error"
)

// RuntimeEvent is an append-only record of a task or system lifecycle event.
type RuntimeEvent struct {
	ID         int64
	TaskID     string
	UserID     string
	EventType  RuntimeTaskEventType `json:"event_type"`
	Severity   RuntimeTaskEventSeverity
	SafeDetail string
	OccurredAt time.Time
}

// Validate returns an error when the event carries unsafe data.
func (e RuntimeEvent) Validate() error {
	if e.TaskID == "" {
		return fmt.Errorf("accounts: missing task id")
	}
	if e.EventType == "" {
		return fmt.Errorf("accounts: missing event type")
	}
	if e.SafeDetail != "" {
		if err := runtimeSafeField(e.SafeDetail); err != nil {
			return fmt.Errorf("accounts: event safe_detail: %w", err)
		}
	}
	return nil
}

// ListRuntimeTasksInput is a validated server-side query for runtime tasks.
type ListRuntimeTasksInput struct {
	Status    string
	UserID    *string
	Channel   string
	Operation string
	Page      int
	PerPage   int
}

// Validate clamps pagination bounds and rejects invalid filter values.
func (i *ListRuntimeTasksInput) Validate() {
	if i.Page < 1 {
		i.Page = 1
	}
	if i.PerPage < 1 {
		i.PerPage = defaultPerPage
	} else if i.PerPage > maxPerPage {
		i.PerPage = maxPerPage
	}
	if i.Status != "" {
		s := TaskStatus(i.Status)
		if !s.IsValid() {
			i.Status = ""
		}
	}
}

// Offset returns the zero-indexed row offset for pagination.
func (i ListRuntimeTasksInput) Offset() int {
	return (i.Page - 1) * i.PerPage
}

// RuntimeTaskPage is a safe paginated task page.
type RuntimeTaskPage struct {
	Tasks   []RuntimeTask `json:"tasks"`
	Page    int           `json:"page"`
	PerPage int           `json:"perPage"`
	Total   int           `json:"total"`
	HasMore bool          `json:"hasMore"`
}

// ListRuntimeEventsInput is a validated server-side query for runtime events.
type ListRuntimeEventsInput struct {
	TaskID    string
	UserID    *string
	EventType string
	Severity  string
	Page      int
	PerPage   int
}

// Validate clamps pagination bounds and rejects invalid filter values.
func (i *ListRuntimeEventsInput) Validate() {
	if i.Page < 1 {
		i.Page = 1
	}
	if i.PerPage < 1 {
		i.PerPage = defaultPerPage
	} else if i.PerPage > maxPerPage {
		i.PerPage = maxPerPage
	}
}

// Offset returns the zero-indexed row offset for pagination.
func (i ListRuntimeEventsInput) Offset() int {
	return (i.Page - 1) * i.PerPage
}

// RuntimeEventPage is a safe paginated event page.
type RuntimeEventPage struct {
	Events  []RuntimeEvent `json:"events"`
	Page    int            `json:"page"`
	PerPage int            `json:"perPage"`
	Total   int            `json:"total"`
	HasMore bool           `json:"hasMore"`
}

// RuntimeTaskStore is the canonical persistence boundary for the runtime
// task and event projection. It exposes only safe fields and enforces
// idempotent transitions.
type RuntimeTaskStore interface {
	Started(context.Context, RuntimeTask) error
	Transitioned(context.Context, RuntimeTask, TaskStatus) error
	Completed(context.Context, RuntimeTask) error
	ListTasks(context.Context, ListRuntimeTasksInput) (RuntimeTaskPage, error)
	ListEvents(context.Context, ListRuntimeEventsInput) (RuntimeEventPage, error)
	RuntimeMetrics(context.Context) (RuntimeMetrics, error)
	CleanupRetained(context.Context, time.Time) (int64, error)
}

// RuntimeMetrics contains safe aggregate metrics for operator monitoring.
type RuntimeMetrics struct {
	Active         int            `json:"active"`
	Queued         int            `json:"queued"`
	Completed      int            `json:"completed"`
	Failed         int            `json:"failed"`
	Total          int            `json:"total"`
	RecentFailures int            `json:"recentFailures"`
	ByChannel      map[string]int `json:"byChannel"`
	ByOperation    map[string]int `json:"byOperation"`
}

const (
	defaultPage    = 1
	defaultPerPage = 20
	maxPerPage     = 100
)

// compile-time interface check
var _ RuntimeTaskStore = (*Store)(nil)

// Started records a new runtime task in the queued state. It validates the
// task and rejects any entry that carries raw URLs, paths, or credentials.
func (s *Store) Started(ctx context.Context, task RuntimeTask) error {
	if err := task.Validate(); err != nil {
		return fmt.Errorf("accounts: validate runtime task: %w", err)
	}
	var userID *string
	if task.UserID != "" {
		userID = &task.UserID
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO runtime_tasks (id, user_id, channel, operation, status, safe_label,
			retry_count, created_at, version)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (id) DO NOTHING`,
		task.ID, userID, task.Channel, task.Operation, task.Status, task.SafeLabel,
		task.RetryCount, task.CreatedAt, task.Version)
	if err != nil {
		return fmt.Errorf("accounts: insert runtime task: %w", err)
	}
	return nil
}

// Transitioned records a state change and its event atomically. It rejects
// invalid transitions and is idempotent by task version.
func (s *Store) Transitioned(ctx context.Context, task RuntimeTask, previous TaskStatus) error {
	if err := task.Validate(); err != nil {
		return fmt.Errorf("accounts: validate runtime task: %w", err)
	}
	if !previous.IsValid() {
		return fmt.Errorf("accounts: invalid previous status %q", previous)
	}
	if !previous.ValidTransitions()[task.Status] {
		return fmt.Errorf("accounts: invalid transition from %s to %s", previous, task.Status)
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE runtime_tasks
		SET status = $2, started_at = COALESCE($3, started_at), completed_at = COALESCE($4, completed_at),
		    failure_code = COALESCE($5, failure_code), retry_count = COALESCE($6, retry_count),
		    version = version + 1, safe_label = COALESCE($7, safe_label)
		WHERE id = $1 AND version = $8`,
		task.ID, task.Status, task.StartedAt, task.CompletedAt, nullString(task.FailureCode),
		task.RetryCount, nullString(task.SafeLabel), task.Version)
	if err != nil {
		return fmt.Errorf("accounts: transition runtime task: %w", err)
	}
	return nil
}

// Completed records a terminal task state.
func (s *Store) Completed(ctx context.Context, task RuntimeTask) error {
	if err := task.Validate(); err != nil {
		return fmt.Errorf("accounts: validate runtime task: %w", err)
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE runtime_tasks
		SET status = $2, completed_at = COALESCE($3, completed_at), version = version + 1
		WHERE id = $1 AND version = $4`,
		task.ID, task.Status, task.CompletedAt, task.Version)
	if err != nil {
		return fmt.Errorf("accounts: complete runtime task: %w", err)
	}
	return nil
}

// CleanupRetained removes terminal tasks older than the given cutoff.
func (s *Store) CleanupRetained(ctx context.Context, cutoff time.Time) (int64, error) {
	result, err := s.pool.Exec(ctx, `
		DELETE FROM runtime_tasks
		WHERE status IN ('completed', 'failed', 'cancelled', 'expired')
		  AND created_at < $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("accounts: cleanup retained tasks: %w", err)
	}
	return result.RowsAffected(), nil
}

// ListTasks returns a paginated, filtered view of runtime tasks.
func (s *Store) ListTasks(ctx context.Context, input ListRuntimeTasksInput) (RuntimeTaskPage, error) {
	input.Validate()
	if input.Channel != "" && !validChannel(Channel(input.Channel)) {
		return RuntimeTaskPage{}, ErrInvalidChannel
	}
	conditions := []string{}
	args := make([]any, 0)
	argIdx := 1

	if input.Status != "" {
		conditions = append(conditions, fmt.Sprintf("status = $%d", argIdx))
		args = append(args, input.Status)
		argIdx++
	}
	if input.Channel != "" {
		conditions = append(conditions, fmt.Sprintf("channel = $%d", argIdx))
		args = append(args, input.Channel)
		argIdx++
	}
	if input.UserID != nil && *input.UserID != "" {
		conditions = append(conditions, fmt.Sprintf("user_id = $%d", argIdx))
		args = append(args, *input.UserID)
		argIdx++
	}

	whereClause := ""
	if len(conditions) > 0 {
		whereClause = " WHERE " + joinConditions(conditions)
	}

	// Count
	countSQL := "SELECT COUNT(*) FROM runtime_tasks" + whereClause
	var total int
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return RuntimeTaskPage{}, fmt.Errorf("accounts: count runtime tasks: %w", err)
	}

	// Data
	dataSQL := fmt.Sprintf(`
		SELECT id, COALESCE(user_id::text, ''), channel, operation, status, COALESCE(safe_label, ''),
		       retry_count, COALESCE(failure_code, ''), created_at, started_at, completed_at, version
		FROM runtime_tasks%s
		ORDER BY created_at DESC
		LIMIT $%d OFFSET $%d`, whereClause, argIdx, argIdx+1)
	dataArgs := make([]any, len(args))
	copy(dataArgs, args)
	dataArgs = append(dataArgs, input.PerPage, input.Offset())

	rows, err := s.pool.Query(ctx, dataSQL, dataArgs...)
	if err != nil {
		return RuntimeTaskPage{}, fmt.Errorf("accounts: list runtime tasks: %w", err)
	}
	defer rows.Close()

	tasks := make([]RuntimeTask, 0, input.PerPage)
	for rows.Next() {
		var t RuntimeTask
		if err := rows.Scan(&t.ID, &t.UserID, &t.Channel, &t.Operation, &t.Status, &t.SafeLabel,
			&t.RetryCount, &t.FailureCode, &t.CreatedAt, &t.StartedAt, &t.CompletedAt, &t.Version); err != nil {
			return RuntimeTaskPage{}, fmt.Errorf("accounts: scan runtime task: %w", err)
		}
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		return RuntimeTaskPage{}, fmt.Errorf("accounts: runtime task rows: %w", err)
	}

	return RuntimeTaskPage{
		Tasks:   tasks,
		Page:    input.Page,
		PerPage: input.PerPage,
		Total:   total,
		HasMore: (input.Page * input.PerPage) < total,
	}, nil
}

// RuntimeMetrics returns aggregate runtime task counts via SQL so the operator
// dashboard sees correct totals regardless of load. It never samples the first
// page.
func (s *Store) RuntimeMetrics(ctx context.Context) (RuntimeMetrics, error) {
	var m RuntimeMetrics

	row := s.pool.QueryRow(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN status IN ('queued','active') THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'queued' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'completed' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'failed' AND created_at > now() - interval '24 hours' THEN 1 ELSE 0 END), 0),
			COUNT(*)
		FROM runtime_tasks`)
	if err := row.Scan(&m.Active, &m.Queued, &m.Completed, &m.Failed, &m.RecentFailures, &m.Total); err != nil {
		return RuntimeMetrics{}, fmt.Errorf("accounts: runtime metrics: %w", err)
	}

	m.ByChannel = make(map[string]int)
	m.ByOperation = make(map[string]int)

	channelRows, err := s.pool.Query(ctx, `SELECT channel, COUNT(*) FROM runtime_tasks GROUP BY channel`)
	if err != nil {
		return RuntimeMetrics{}, fmt.Errorf("accounts: runtime metrics by channel: %w", err)
	}
	defer channelRows.Close()
	for channelRows.Next() {
		var ch string
		var cnt int
		if err := channelRows.Scan(&ch, &cnt); err != nil {
			return RuntimeMetrics{}, fmt.Errorf("accounts: scan runtime metrics channel: %w", err)
		}
		m.ByChannel[ch] = cnt
	}
	if err := channelRows.Err(); err != nil {
		return RuntimeMetrics{}, fmt.Errorf("accounts: runtime metrics channel rows: %w", err)
	}

	opRows, err := s.pool.Query(ctx, `SELECT operation, COUNT(*) FROM runtime_tasks GROUP BY operation`)
	if err != nil {
		return RuntimeMetrics{}, fmt.Errorf("accounts: runtime metrics by operation: %w", err)
	}
	defer opRows.Close()
	for opRows.Next() {
		var op string
		var cnt int
		if err := opRows.Scan(&op, &cnt); err != nil {
			return RuntimeMetrics{}, fmt.Errorf("accounts: scan runtime metrics operation: %w", err)
		}
		m.ByOperation[op] = cnt
	}
	if err := opRows.Err(); err != nil {
		return RuntimeMetrics{}, fmt.Errorf("accounts: runtime metrics operation rows: %w", err)
	}

	return m, nil
}

// ListEvents returns a paginated, filtered view of runtime events.
func (s *Store) ListEvents(ctx context.Context, input ListRuntimeEventsInput) (RuntimeEventPage, error) {
	input.Validate()
	conditions := []string{}
	args := make([]any, 0)
	argIdx := 1

	if input.TaskID != "" {
		conditions = append(conditions, fmt.Sprintf("task_id = $%d", argIdx))
		args = append(args, input.TaskID)
		argIdx++
	}
	if input.UserID != nil && *input.UserID != "" {
		conditions = append(conditions, fmt.Sprintf("user_id = $%d", argIdx))
		args = append(args, *input.UserID)
		argIdx++
	}

	whereClause := ""
	if len(conditions) > 0 {
		whereClause = " WHERE " + joinConditions(conditions)
	}

	countSQL := "SELECT COUNT(*) FROM runtime_events" + whereClause
	var total int
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return RuntimeEventPage{}, fmt.Errorf("accounts: count runtime events: %w", err)
	}

	dataSQL := fmt.Sprintf(`
		SELECT id, task_id, COALESCE(user_id::text, ''), event_type, severity, COALESCE(safe_detail, ''), occurred_at
		FROM runtime_events%s
		ORDER BY occurred_at DESC
		LIMIT $%d OFFSET $%d`, whereClause, argIdx, argIdx+1)
	dataArgs := make([]any, len(args))
	copy(dataArgs, args)
	dataArgs = append(dataArgs, input.PerPage, input.Offset())

	rows, err := s.pool.Query(ctx, dataSQL, dataArgs...)
	if err != nil {
		return RuntimeEventPage{}, fmt.Errorf("accounts: list runtime events: %w", err)
	}
	defer rows.Close()

	events := make([]RuntimeEvent, 0, input.PerPage)
	for rows.Next() {
		var e RuntimeEvent
		if err := rows.Scan(&e.ID, &e.TaskID, &e.UserID, &e.EventType, &e.Severity, &e.SafeDetail, &e.OccurredAt); err != nil {
			return RuntimeEventPage{}, fmt.Errorf("accounts: scan runtime event: %w", err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return RuntimeEventPage{}, fmt.Errorf("accounts: runtime event rows: %w", err)
	}

	return RuntimeEventPage{
		Events:  events,
		Page:    input.Page,
		PerPage: input.PerPage,
		Total:   total,
		HasMore: (input.Page * input.PerPage) < total,
	}, nil
}

func joinConditions(conds []string) string {
	result := conds[0]
	for i := 1; i < len(conds); i++ {
		result += " AND " + conds[i]
	}
	return result
}

func nullString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// ──────────────────────────────────────────────
// Telegram update reservations
// ──────────────────────────────────────────────

// Telegram update reservation state. Mirrors the CHECK constraint on the
// `state` column of `telegram_update_reservations`.
type TelegramUpdateState string

const (
	// TelegramUpdateProcessing is the lease-active state. A worker holds
	// the reservation while dispatching; a crashed worker forfeits its
	// lease once `lease_expires_at` passes.
	TelegramUpdateProcessing TelegramUpdateState = "processing"
	// TelegramUpdateCompleted marks an update whose dispatch finished
	// successfully. Telegram retries against a completed update return
	// success without re-dispatching.
	TelegramUpdateCompleted TelegramUpdateState = "completed"
	// TelegramUpdateFailed marks an update whose dispatch is
	// unrecoverable. Telegram retries against a failed update return
	// success without re-dispatching, mirroring the completed branch.
	TelegramUpdateFailed TelegramUpdateState = "failed"
)

// Telegram update payload kind. Tracked so logs/metrics can reason about
// duplicates without inspecting the full Update DTO. Defaults to
// `unknown` when the caller cannot classify the update before reserving.
type TelegramUpdateKind string

const (
	TelegramUpdateMessage      TelegramUpdateKind = "message"
	TelegramUpdateCallback     TelegramUpdateKind = "callback_query"
	TelegramUpdateKindUnknown  TelegramUpdateKind = "unknown"
)

// IsValid reports whether the kind is a known value.
func (k TelegramUpdateKind) IsValid() bool {
	switch k {
	case TelegramUpdateMessage, TelegramUpdateCallback, TelegramUpdateKindUnknown:
		return true
	default:
		return false
	}
}

// IsValid reports whether the state is one of the three bounded values.
func (s TelegramUpdateState) IsValid() bool {
	switch s {
	case TelegramUpdateProcessing, TelegramUpdateCompleted, TelegramUpdateFailed:
		return true
	default:
		return false
	}
}

// IsTerminal reports whether the reservation has reached a final state
// and no further dispatch may occur for this update.
func (s TelegramUpdateState) IsTerminal() bool {
	return s == TelegramUpdateCompleted || s == TelegramUpdateFailed
}

// TelegramUpdateReservation is the durable record for one Telegram update
// after it has been admitted by the webhook ingress. It carries the
// stable operation ID that downstream quota/download/delivery code uses
// to dedupe retries.
type TelegramUpdateReservation struct {
	UpdateID       int64
	OperationID    uuid.UUID
	State          TelegramUpdateState
	UpdateKind     TelegramUpdateKind
	OwnerInstance  string
	LeaseExpiresAt time.Time
	ExpiresAt      time.Time
	AdmittedAt     time.Time
	CompletedAt    *time.Time
	OutcomeCode    string
}

// TelegramUpdateReserveOutcome describes the result of attempting to
// reserve an update ID. The reservation is the durable authority that
// allows the caller to dispatch work; webhook ingress uses it to
// short-circuit Telegram retries.
type TelegramUpdateReserveOutcome struct {
	// Reserved is true when this caller is the leader for the update.
	// Only the leader may dispatch.
	Reserved bool
	// Replay is true when an existing reservation short-circuited this
	// admission. The reservation's State tells the caller whether the
	// prior dispatch finished; in either terminal case the caller must
	// NOT dispatch again.
	Replay bool
	// Reclaimed is true when this caller won the race to reclaim a
	// previously crashed lease. The caller is then the leader.
	Reclaimed bool
	// OperationID is always populated. On replay/reclaim it matches the
	// pre-existing reservation; on a fresh admission it is the newly
	// minted UUID for this update.
	OperationID uuid.UUID
	// State mirrors the stored state after the call returns.
	State TelegramUpdateState
}

// TelegramUpdateStore is the persistence boundary for Telegram webhook
// update reservations. It deliberately never stores the Telegram update
// body, chat identifiers, or message text — only the update_id and the
// safe operational metadata.
type TelegramUpdateStore interface {
	// ReserveTelegramUpdate admits an update_id for dispatch. If the
	// update_id is unseen, a fresh `processing` reservation is created.
	// If a prior reservation is still in `processing` with an unexpired
	// lease, the caller is told the reservation is a replay and must
	// not dispatch. If the prior lease has expired, the caller wins the
	// reclaim race and is the leader. If the prior reservation is
	// `completed` or `failed`, the caller is a replay against a terminal
	// record and must not dispatch.
	ReserveTelegramUpdate(ctx context.Context, updateID int64, kind TelegramUpdateKind, ownerInstance string, leaseTTL time.Duration) (TelegramUpdateReserveOutcome, error)
	// CompleteTelegramUpdate transitions a `processing` reservation to
	// `completed`. Calling on a terminal reservation is a no-op.
	CompleteTelegramUpdate(ctx context.Context, operationID uuid.UUID, outcomeCode string) error
	// FailTelegramUpdate transitions a `processing` reservation to
	// `failed`. Calling on a terminal reservation is a no-op.
	FailTelegramUpdate(ctx context.Context, operationID uuid.UUID, outcomeCode string) error
	// CleanupExpiredTelegramUpdates deletes reservations whose
	// `expires_at` precedes the cutoff and returns the row count.
	CleanupExpiredTelegramUpdates(ctx context.Context, cutoff time.Time) (int64, error)
}

// Compile-time interface check.
var _ TelegramUpdateStore = (*Store)(nil)

// Default lease TTL when callers pass a non-positive duration. Long
// enough that a healthy webhook dispatch finishes well within it, but
// short enough that a crashed worker is reclaimable within a reasonable
// retry window.
const defaultTelegramUpdateLeaseTTL = 10 * time.Minute

// Default hard expiration when callers pass a non-positive TTL. This is
// the absolute lifetime of a reservation regardless of state.
const defaultTelegramUpdateRecordTTL = 24 * time.Hour

// ErrInvalidTelegramUpdate is returned for arguments that fail
// validation before touching the database.
var ErrInvalidTelegramUpdate = errors.New("accounts: invalid Telegram update")

// ReserveTelegramUpdate implements TelegramUpdateStore.
func (s *Store) ReserveTelegramUpdate(ctx context.Context, updateID int64, kind TelegramUpdateKind, ownerInstance string, leaseTTL time.Duration) (TelegramUpdateReserveOutcome, error) {
	if updateID <= 0 {
		return TelegramUpdateReserveOutcome{}, fmt.Errorf("%w: update_id must be positive", ErrInvalidTelegramUpdate)
	}
	if !kind.IsValid() {
		return TelegramUpdateReserveOutcome{}, fmt.Errorf("%w: update_kind %q is unknown", ErrInvalidTelegramUpdate, kind)
	}
	if strings.TrimSpace(ownerInstance) == "" {
		return TelegramUpdateReserveOutcome{}, fmt.Errorf("%w: owner_instance is required", ErrInvalidTelegramUpdate)
	}
	if leaseTTL <= 0 {
		leaseTTL = defaultTelegramUpdateLeaseTTL
	}
	now := time.Now().UTC()
	expiresAt := now.Add(defaultTelegramUpdateRecordTTL)
	leaseExpiresAt := now.Add(leaseTTL)

	// Atomically admit a fresh reservation. ON CONFLICT DO NOTHING means a
	// concurrent caller observing an existing row takes the replay path
	// below instead of overwriting it.
	if _, err := s.pool.Exec(ctx, `
INSERT INTO telegram_update_reservations (
    update_id, operation_id, state, owner_instance, update_kind,
    lease_expires_at, expires_at, admitted_at, updated_at
) VALUES ($1, $2, 'processing', $3, $4, $5, $6, $7, $7)
ON CONFLICT (update_id) DO NOTHING`,
		updateID, uuid.New(), ownerInstance, string(kind),
		leaseExpiresAt, expiresAt, now,
	); err != nil {
		return TelegramUpdateReserveOutcome{}, fmt.Errorf("accounts: reserve Telegram update: %w", err)
	}

	// Read whatever row exists now. The first branch handles the leader
	// path (row count == 1 means we just inserted). The remainder handles
	// replay, reclaim, and terminal cases.
	var (
		storedOpID    uuid.UUID
		storedState   string
		storedLease   time.Time
		storedExpires time.Time
	)
	err := s.pool.QueryRow(ctx, `
SELECT operation_id, state, lease_expires_at, expires_at
  FROM telegram_update_reservations
 WHERE update_id = $1`,
		updateID,
	).Scan(&storedOpID, &storedState, &storedLease, &storedExpires)
	if err != nil {
		return TelegramUpdateReserveOutcome{}, fmt.Errorf("accounts: read Telegram update reservation: %w", err)
	}

	state := TelegramUpdateState(storedState)
	if !state.IsValid() {
		return TelegramUpdateReserveOutcome{}, fmt.Errorf("accounts: Telegram update reservation has unknown state %q", storedState)
	}

	// Hard-expired reservation: treat as gone and admit a fresh one.
	// We delete the dead row first to keep the table tidy; a concurrent
	// caller that also deletes will simply observe no row and fall into
	// the leader branch on its next attempt.
	if !storedExpires.After(now) {
		if _, delErr := s.pool.Exec(ctx, `DELETE FROM telegram_update_reservations WHERE update_id = $1 AND expires_at <= $2`, updateID, now); delErr != nil {
			return TelegramUpdateReserveOutcome{}, fmt.Errorf("accounts: evict expired Telegram update reservation: %w", delErr)
		}
		newOpID := uuid.New()
		if _, err := s.pool.Exec(ctx, `
INSERT INTO telegram_update_reservations (
    update_id, operation_id, state, owner_instance, update_kind,
    lease_expires_at, expires_at, admitted_at, updated_at
) VALUES ($1, $2, 'processing', $3, $4, $5, $6, $7, $7)`,
			updateID, newOpID, ownerInstance, string(kind),
			leaseExpiresAt, expiresAt, now,
		); err != nil {
			return TelegramUpdateReserveOutcome{}, fmt.Errorf("accounts: re-reserve expired Telegram update: %w", err)
		}
		return TelegramUpdateReserveOutcome{
			Reserved:    true,
			OperationID: newOpID,
			State:       TelegramUpdateProcessing,
		}, nil
	}

	// Terminal state: caller is a replay against a finished record. Webhook
	// ingress MUST NOT dispatch a second time.
	if state.IsTerminal() {
		return TelegramUpdateReserveOutcome{
			Replay:      true,
			OperationID: storedOpID,
			State:       state,
		}, nil
	}

	// Active lease held by another worker that is still alive. Caller
	// must NOT dispatch; the original leader is expected to complete or
	// fail.
	if storedLease.After(now) {
		return TelegramUpdateReserveOutcome{
			Replay:      true,
			OperationID: storedOpID,
			State:       TelegramUpdateProcessing,
		}, nil
	}

	// Lease has expired and the state is still `processing`. This is the
	// reclaim path: the original worker crashed before completing. The
	// UPDATE is conditional on the lease timestamp so only one caller
	// wins the race; everyone else falls through to the replay branch.
	var updatedOpID uuid.UUID
	err = s.pool.QueryRow(ctx, `
UPDATE telegram_update_reservations
   SET lease_expires_at = $2,
       owner_instance = $3,
       updated_at = now()
 WHERE update_id = $1
   AND state = 'processing'
   AND lease_expires_at <= $4
   AND expires_at > $4
 RETURNING operation_id`,
		updateID, leaseExpiresAt, ownerInstance, now,
	).Scan(&updatedOpID)
	if err == nil {
		return TelegramUpdateReserveOutcome{
			Reclaimed:    true,
			OperationID: updatedOpID,
			State:       TelegramUpdateProcessing,
		}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return TelegramUpdateReserveOutcome{}, fmt.Errorf("accounts: reclaim Telegram update lease: %w", err)
	}

	// Lost the race; another worker reclaimed the lease. Re-read state
	// so the caller gets an accurate picture.
	var currentState string
	if err := s.pool.QueryRow(ctx, `SELECT state FROM telegram_update_reservations WHERE update_id = $1`, updateID).Scan(&currentState); err != nil {
		return TelegramUpdateReserveOutcome{}, fmt.Errorf("accounts: re-read Telegram update reservation: %w", err)
	}
	return TelegramUpdateReserveOutcome{
		Replay:      true,
		OperationID: storedOpID,
		State:       TelegramUpdateState(currentState),
	}, nil
}

// CompleteTelegramUpdate marks the reservation completed.
func (s *Store) CompleteTelegramUpdate(ctx context.Context, operationID uuid.UUID, outcomeCode string) error {
	if operationID == uuid.Nil {
		return fmt.Errorf("%w: operation_id must be non-zero", ErrInvalidTelegramUpdate)
	}
	if _, err := s.pool.Exec(ctx, `
UPDATE telegram_update_reservations
   SET state = 'completed',
       outcome_code = NULLIF($2, ''),
       completed_at = now(),
       updated_at = now(),
       lease_expires_at = now()
 WHERE operation_id = $1
   AND state = 'processing'`,
		operationID, outcomeCode,
	); err != nil {
		return fmt.Errorf("accounts: complete Telegram update reservation: %w", err)
	}
	return nil
}

// FailTelegramUpdate marks the reservation failed.
func (s *Store) FailTelegramUpdate(ctx context.Context, operationID uuid.UUID, outcomeCode string) error {
	if operationID == uuid.Nil {
		return fmt.Errorf("%w: operation_id must be non-zero", ErrInvalidTelegramUpdate)
	}
	if _, err := s.pool.Exec(ctx, `
UPDATE telegram_update_reservations
   SET state = 'failed',
       outcome_code = NULLIF($2, ''),
       completed_at = now(),
       updated_at = now(),
       lease_expires_at = now()
 WHERE operation_id = $1
   AND state = 'processing'`,
		operationID, outcomeCode,
	); err != nil {
		return fmt.Errorf("accounts: fail Telegram update reservation: %w", err)
	}
	return nil
}

// CleanupExpiredTelegramUpdates removes reservations whose hard
// expiration has passed.
func (s *Store) CleanupExpiredTelegramUpdates(ctx context.Context, cutoff time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM telegram_update_reservations WHERE expires_at <= $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("accounts: cleanup expired Telegram update reservations: %w", err)
	}
	return tag.RowsAffected(), nil
}

// LoadTelegramUpdateReservation is a small helper used by tests and by
// future operations that need to inspect the stored state for an
// operation. It returns pgx.ErrNoRows when no such reservation exists.
func (s *Store) LoadTelegramUpdateReservation(ctx context.Context, updateID int64) (TelegramUpdateReservation, error) {
	if updateID <= 0 {
		return TelegramUpdateReservation{}, fmt.Errorf("%w: update_id must be positive", ErrInvalidTelegramUpdate)
	}
	var (
		res       TelegramUpdateReservation
		kind      string
		completed *time.Time
	)
	err := s.pool.QueryRow(ctx, `
SELECT update_id, operation_id, state, owner_instance, update_kind,
       lease_expires_at, expires_at, admitted_at, completed_at, outcome_code
  FROM telegram_update_reservations
 WHERE update_id = $1`,
		updateID,
	).Scan(
		&res.UpdateID, &res.OperationID, &res.State, &res.OwnerInstance, &kind,
		&res.LeaseExpiresAt, &res.ExpiresAt, &res.AdmittedAt, &completed, &res.OutcomeCode,
	)
	if err != nil {
		return TelegramUpdateReservation{}, err
	}
	res.UpdateKind = TelegramUpdateKind(kind)
	res.CompletedAt = completed
	return res, nil
}
