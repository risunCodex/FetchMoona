package accounts

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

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
			username_snapshot = EXCLUDED.username_snapshot,
			language = EXCLUDED.language
		RETURNING telegram_id, COALESCE(user_id::text, ''), chat_id,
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
	identity, err := scanTelegramIdentity(s.pool.QueryRow(ctx, `
		SELECT telegram_id, COALESCE(user_id::text, ''), chat_id,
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
		       COALESCE(username_snapshot, ''), language, status, linked_at, unlinked_at,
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
		       COALESCE(username_snapshot, ''), language, status, linked_at, unlinked_at,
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
			username_snapshot = EXCLUDED.username_snapshot,
			language = EXCLUDED.language,
			linked_at = EXCLUDED.linked_at,
			unlinked_at = NULL
		WHERE telegram_identities.user_id IS NULL
		   OR telegram_identities.unlinked_at IS NOT NULL
		   OR telegram_identities.user_id = EXCLUDED.user_id
		RETURNING telegram_id, COALESCE(user_id::text, ''), chat_id,
			COALESCE(username_snapshot, ''), language, status, linked_at, unlinked_at,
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
