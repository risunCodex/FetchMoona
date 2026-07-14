package accounts

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// UpsertTelegramIdentity records the stable numeric Telegram identity and
// mutable delivery metadata. A username is only metadata and never identity.
func (s *Store) UpsertTelegramIdentity(ctx context.Context, input TelegramIdentityInput) (TelegramIdentity, error) {
	input, err := normalizeTelegramIdentityInput(input)
	if err != nil {
		return TelegramIdentity{}, err
	}
	identity, err := scanTelegramIdentity(s.pool.QueryRow(ctx, `
		INSERT INTO telegram_identities (telegram_id, chat_id, username_snapshot, language)
		VALUES ($1, $2, NULLIF($3, ''), $4)
		ON CONFLICT (telegram_id) DO UPDATE
		SET chat_id = EXCLUDED.chat_id,
			username_snapshot = EXCLUDED.username_snapshot,
			language = EXCLUDED.language
		RETURNING telegram_id, COALESCE(account_id::text, ''), chat_id,
			COALESCE(username_snapshot, ''), language, status, linked_at, unlinked_at,
			created_at, updated_at`,
		input.TelegramID, input.ChatID, input.UsernameSnapshot, input.Language))
	if err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: upsert Telegram identity: %w", err)
	}
	return identity, nil
}

// ResolveTelegramIdentity reads an already-recorded numeric Telegram identity.
func (s *Store) ResolveTelegramIdentity(ctx context.Context, telegramID int64) (TelegramIdentity, error) {
	if telegramID <= 0 {
		return TelegramIdentity{}, ErrInvalidTelegramID
	}
	identity, err := scanTelegramIdentity(s.pool.QueryRow(ctx, `
		SELECT telegram_id, COALESCE(account_id::text, ''), chat_id,
		       COALESCE(username_snapshot, ''), language, status, linked_at, unlinked_at,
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

// ConsumeTelegram charges a linked, active Telegram identity against the same
// global account quota used by web and API. Guests are intentionally handled
// outside this account package by the bounded Telegram guest policy.
func (s *Store) ConsumeTelegram(ctx context.Context, input TelegramConsumeInput) (ConsumeResult, error) {
	if input.TelegramID <= 0 {
		return ConsumeResult{}, ErrInvalidTelegramID
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return ConsumeResult{}, fmt.Errorf("accounts: begin Telegram quota consumption: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL TIME ZONE 'UTC'`); err != nil {
		return ConsumeResult{}, fmt.Errorf("accounts: set UTC Telegram quota timezone: %w", err)
	}
	var accountID string
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(account_id::text, '') FROM telegram_identities WHERE telegram_id = $1`, input.TelegramID).Scan(&accountID); err == pgx.ErrNoRows {
		return ConsumeResult{}, ErrTelegramIdentityNotFound
	} else if err != nil {
		return ConsumeResult{}, fmt.Errorf("accounts: locate Telegram identity for quota: %w", err)
	}
	if accountID == "" {
		return ConsumeResult{}, ErrTelegramUnlinked
	}
	// Unlink and link-code consumption lock the account before the identity;
	// preserve that order here, then re-read the locked identity before charging.
	if _, err := s.lockActiveAccount(ctx, tx, accountID); err != nil {
		return ConsumeResult{}, err
	}
	identity, err := scanTelegramIdentity(tx.QueryRow(ctx, `
		SELECT telegram_id, COALESCE(account_id::text, ''), chat_id,
		       COALESCE(username_snapshot, ''), language, status, linked_at, unlinked_at,
		       created_at, updated_at
		FROM telegram_identities WHERE telegram_id = $1 FOR UPDATE`, input.TelegramID))
	if err != nil {
		return ConsumeResult{}, fmt.Errorf("accounts: lock Telegram identity for quota: %w", err)
	}
	if identity.Status == TelegramBanned {
		return ConsumeResult{}, ErrTelegramBanned
	}
	if identity.AccountID != accountID || identity.UnlinkedAt != nil {
		return ConsumeResult{}, ErrTelegramUnlinked
	}
	consumeInput, err := ValidateConsumeInput(ConsumeInput{
		AccountID: accountID,
		Channel:   ChannelTelegram,
		Operation: input.Operation,
		Cost:      input.Cost,
		RequestID: input.RequestID,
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

// IssueTelegramLinkCode invalidates an account's pending code and returns a new
// random link proof once. Only its SHA-256 hash is persisted.
func (s *Store) IssueTelegramLinkCode(ctx context.Context, input IssueTelegramLinkCodeInput) (IssuedTelegramLinkCode, error) {
	if !validUUID(input.AccountID) {
		return IssuedTelegramLinkCode{}, ErrInvalidAccountID
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return IssuedTelegramLinkCode{}, fmt.Errorf("accounts: begin link code creation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := s.lockActiveAccount(ctx, tx, input.AccountID); err != nil {
		return IssuedTelegramLinkCode{}, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE telegram_link_codes SET consumed_at = now()
		WHERE account_id = $1 AND consumed_at IS NULL`, input.AccountID); err != nil {
		return IssuedTelegramLinkCode{}, fmt.Errorf("accounts: invalidate prior link codes: %w", err)
	}

	expiresAt := time.Now().UTC().Add(s.options.LinkCodeTTL)
	for attempt := 0; attempt < 3; attempt++ {
		code, err := GenerateLinkCode()
		if err != nil {
			return IssuedTelegramLinkCode{}, err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO telegram_link_codes (account_id, code_hash, expires_at)
			VALUES ($1, $2, $3)`, input.AccountID, HashCredential(code), expiresAt)
		if err == nil {
			if err := writeAuditEvent(ctx, tx, AuditEvent{
				ActorAccountID:     input.ActorAccountID,
				ActorConsoleUserID: input.ActorConsoleUserID,
				ActorKind:          auditActorKind(input.ActorConsoleUserID),
				TargetAccountID:    input.AccountID,
				Action:             "telegram_link_code.issue",
				Reason:             input.AuditReason,
			}); err != nil {
				return IssuedTelegramLinkCode{}, err
			}
			if err := tx.Commit(ctx); err != nil {
				return IssuedTelegramLinkCode{}, fmt.Errorf("accounts: commit link code creation: %w", err)
			}
			return IssuedTelegramLinkCode{Code: code, ExpiresAt: expiresAt}, nil
		}
		if pgErr, ok := err.(*pgconn.PgError); !ok || pgErr.Code != "23505" {
			return IssuedTelegramLinkCode{}, fmt.Errorf("accounts: persist link code: %w", err)
		}
	}
	return IssuedTelegramLinkCode{}, fmt.Errorf("accounts: link code hash collision after retries")
}

// ConsumeTelegramLinkCode atomically verifies and consumes a one-time proof,
// binds the numeric Telegram identity, and audits the linking action.
func (s *Store) ConsumeTelegramLinkCode(ctx context.Context, input ConsumeTelegramLinkCodeInput) (TelegramIdentity, error) {
	code := normalizeLinkCode(input.Code)
	if code == "" || len(code) > 128 {
		return TelegramIdentity{}, ErrInvalidLinkCode
	}
	identityInput, err := normalizeTelegramIdentityInput(input.TelegramIdentity)
	if err != nil {
		return TelegramIdentity{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: begin Telegram link: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	codeHash := HashCredential(code)
	var accountID string
	if err := tx.QueryRow(ctx, `
		SELECT account_id FROM telegram_link_codes WHERE code_hash = $1`, codeHash).Scan(&accountID); err == pgx.ErrNoRows {
		return TelegramIdentity{}, ErrInvalidLinkCode
	} else if err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: locate link code: %w", err)
	}
	// Link-code issue and unlink lock the account before pending code rows. Take
	// the same lock first here to prevent cross-order deadlocks during races.
	if _, err := s.lockActiveAccount(ctx, tx, accountID); err != nil {
		return TelegramIdentity{}, err
	}
	var lockedAccountID string
	var expiresAt time.Time
	var consumedAt *time.Time
	err = tx.QueryRow(ctx, `
		SELECT account_id, expires_at, consumed_at
		FROM telegram_link_codes
		WHERE code_hash = $1
		FOR UPDATE`, codeHash).Scan(&lockedAccountID, &expiresAt, &consumedAt)
	if err == pgx.ErrNoRows || lockedAccountID != accountID {
		return TelegramIdentity{}, ErrInvalidLinkCode
	}
	if err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: lock link code: %w", err)
	}
	if consumedAt != nil {
		return TelegramIdentity{}, ErrLinkCodeConsumed
	}
	if !expiresAt.After(time.Now().UTC()) {
		return TelegramIdentity{}, ErrLinkCodeExpired
	}

	current, err := scanTelegramIdentity(tx.QueryRow(ctx, `
		SELECT telegram_id, COALESCE(account_id::text, ''), chat_id,
		       COALESCE(username_snapshot, ''), language, status, linked_at, unlinked_at,
		       created_at, updated_at
		FROM telegram_identities WHERE telegram_id = $1 FOR UPDATE`, identityInput.TelegramID))
	if err != nil && err != pgx.ErrNoRows {
		return TelegramIdentity{}, fmt.Errorf("accounts: lock Telegram identity: %w", err)
	}
	if err == nil && current.AccountID != "" && current.UnlinkedAt == nil && current.AccountID != accountID {
		return TelegramIdentity{}, ErrTelegramAlreadyLinked
	}
	if err == nil && current.Status == TelegramBanned {
		return TelegramIdentity{}, ErrTelegramBanned
	}
	var linkedTelegramID int64
	err = tx.QueryRow(ctx, `
		SELECT telegram_id FROM telegram_identities
		WHERE account_id = $1 AND unlinked_at IS NULL AND telegram_id <> $2
		FOR UPDATE`, accountID, identityInput.TelegramID).Scan(&linkedTelegramID)
	if err == nil {
		return TelegramIdentity{}, ErrAccountAlreadyLinked
	}
	if err != pgx.ErrNoRows {
		return TelegramIdentity{}, fmt.Errorf("accounts: inspect account Telegram link: %w", err)
	}

	linkedAt := time.Now().UTC()
	identity, err := scanTelegramIdentity(tx.QueryRow(ctx, `
		INSERT INTO telegram_identities (
			telegram_id, account_id, chat_id, username_snapshot, language, linked_at, unlinked_at
		) VALUES ($1, $2, $3, NULLIF($4, ''), $5, $6, NULL)
		ON CONFLICT (telegram_id) DO UPDATE SET
			account_id = EXCLUDED.account_id,
			chat_id = EXCLUDED.chat_id,
			username_snapshot = EXCLUDED.username_snapshot,
			language = EXCLUDED.language,
			linked_at = EXCLUDED.linked_at,
			unlinked_at = NULL
		WHERE telegram_identities.account_id IS NULL
		   OR telegram_identities.unlinked_at IS NOT NULL
		   OR telegram_identities.account_id = EXCLUDED.account_id
		RETURNING telegram_id, COALESCE(account_id::text, ''), chat_id,
			COALESCE(username_snapshot, ''), language, status, linked_at, unlinked_at,
			created_at, updated_at`,
		identityInput.TelegramID, accountID, identityInput.ChatID, identityInput.UsernameSnapshot,
		identityInput.Language, linkedAt))
	if err == pgx.ErrNoRows {
		return TelegramIdentity{}, ErrTelegramAlreadyLinked
	}
	if err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: attach Telegram identity: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE telegram_link_codes
		SET consumed_at = now(), consumed_telegram_id = $2
		WHERE code_hash = $1`, codeHash, identityInput.TelegramID); err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: consume link code: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE telegram_link_codes SET consumed_at = now()
		WHERE account_id = $1 AND consumed_at IS NULL`, accountID); err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: invalidate remaining link codes: %w", err)
	}
	if err := writeAuditEvent(ctx, tx, AuditEvent{
		ActorKind:       "telegram_user",
		TargetAccountID: accountID,
		Action:          "telegram.link",
		Metadata:        map[string]any{"telegram_id": identityInput.TelegramID},
	}); err != nil {
		return TelegramIdentity{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return TelegramIdentity{}, fmt.Errorf("accounts: commit Telegram link: %w", err)
	}
	return identity, nil
}

func (s *Store) UnlinkTelegram(ctx context.Context, accountID string, actor AuditEvent) error {
	if !validUUID(accountID) {
		return ErrInvalidAccountID
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("accounts: begin Telegram unlink: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := s.lockAccount(ctx, tx, accountID); err != nil {
		return err
	}
	var telegramID int64
	if err := tx.QueryRow(ctx, `
		UPDATE telegram_identities
		SET account_id = NULL, unlinked_at = now()
		WHERE account_id = $1 AND unlinked_at IS NULL
		RETURNING telegram_id`, accountID).Scan(&telegramID); err == pgx.ErrNoRows {
		return ErrTelegramUnlinked
	} else if err != nil {
		return fmt.Errorf("accounts: unlink Telegram identity: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE telegram_link_codes SET consumed_at = now()
		WHERE account_id = $1 AND consumed_at IS NULL`, accountID); err != nil {
		return fmt.Errorf("accounts: invalidate link codes during unlink: %w", err)
	}
	actor.TargetAccountID = accountID
	actor.ActorKind = nonemptyActorKind(actor.ActorKind)
	actor.Action = "telegram.unlink"
	if actor.Metadata == nil {
		actor.Metadata = map[string]any{}
	}
	actor.Metadata["telegram_id"] = telegramID
	if err := writeAuditEvent(ctx, tx, actor); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("accounts: commit Telegram unlink: %w", err)
	}
	return nil
}

func normalizeTelegramIdentityInput(input TelegramIdentityInput) (TelegramIdentityInput, error) {
	if input.TelegramID <= 0 || input.ChatID == 0 {
		return TelegramIdentityInput{}, ErrInvalidTelegramID
	}
	input.UsernameSnapshot = strings.TrimSpace(input.UsernameSnapshot)
	if len(input.UsernameSnapshot) > 128 {
		return TelegramIdentityInput{}, ErrInvalidTelegramID
	}
	input.Language = strings.ToLower(strings.TrimSpace(input.Language))
	if input.Language == "" {
		input.Language = "id"
	}
	if input.Language != "id" && input.Language != "en" {
		return TelegramIdentityInput{}, ErrInvalidTelegramID
	}
	return input, nil
}

func scanTelegramIdentity(row scanner) (TelegramIdentity, error) {
	var identity TelegramIdentity
	if err := row.Scan(
		&identity.TelegramID, &identity.AccountID, &identity.ChatID, &identity.UsernameSnapshot,
		&identity.Language, &identity.Status, &identity.LinkedAt, &identity.UnlinkedAt,
		&identity.CreatedAt, &identity.UpdatedAt,
	); err != nil {
		return TelegramIdentity{}, err
	}
	return identity, nil
}

func nonemptyActorKind(value string) string {
	if value == "console_user" || value == "system" || value == "telegram_user" {
		return value
	}
	return "system"
}
