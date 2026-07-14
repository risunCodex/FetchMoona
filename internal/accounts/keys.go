package accounts

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ResolveAPIKey resolves a raw client credential to its active account-bound
// key. The key is hashed before the query; raw credentials are never persisted.
func (s *Store) ResolveAPIKey(ctx context.Context, rawKey string) (ResolvedAPIKey, error) {
	if !validRawAPIKey(rawKey) {
		return ResolvedAPIKey{}, ErrInvalidAPIKey
	}
	keyHash := HashCredential(rawKey)
	resolved, err := scanResolvedAPIKey(s.pool.QueryRow(ctx, `
		UPDATE account_api_keys AS key
		SET last_used_at = now()
		FROM accounts AS account
		WHERE key.key_hash = $1
		  AND key.revoked_at IS NULL
		  AND account.id = key.account_id
		  AND account.status = 'active'
		RETURNING key.id, key.account_id, key.name, key.scopes, key.rate_limit_override,
		          key.created_at, key.last_used_at, key.revoked_at,
		          account.id, account.console_user_id, account.plan, account.daily_quota_limit,
		          account.status, account.created_at, account.updated_at`, keyHash))
	if err == nil {
		if statusErr := accountStatusError(resolved.Account.Status); statusErr != nil {
			return ResolvedAPIKey{}, statusErr
		}
		return resolved, nil
	}
	if err != pgx.ErrNoRows {
		return ResolvedAPIKey{}, fmt.Errorf("accounts: resolve API key: %w", err)
	}

	var revoked bool
	var status AccountStatus
	err = s.pool.QueryRow(ctx, `
		SELECT key.revoked_at IS NOT NULL, account.status
		FROM account_api_keys AS key
		JOIN accounts AS account ON account.id = key.account_id
		WHERE key.key_hash = $1`, keyHash).Scan(&revoked, &status)
	if err == pgx.ErrNoRows {
		return ResolvedAPIKey{}, ErrInvalidAPIKey
	}
	if err != nil {
		return ResolvedAPIKey{}, fmt.Errorf("accounts: inspect API key: %w", err)
	}
	if revoked {
		return ResolvedAPIKey{}, ErrAPIKeyRevoked
	}
	if statusErr := accountStatusError(status); statusErr != nil {
		return ResolvedAPIKey{}, statusErr
	}
	return ResolvedAPIKey{}, ErrInvalidAPIKey
}

func (s *Store) CreateAPIKey(ctx context.Context, input CreateAPIKeyInput) (CreatedAPIKey, error) {
	if !validUUID(input.AccountID) {
		return CreatedAPIKey{}, ErrInvalidAccountID
	}
	name, err := ValidateAPIKeyName(input.Name)
	if err != nil {
		return CreatedAPIKey{}, err
	}
	scopes, override, err := normalizeKeySettings(input.Scopes, input.RateLimitOverride)
	if err != nil {
		return CreatedAPIKey{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CreatedAPIKey{}, fmt.Errorf("accounts: begin create API key: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	account, err := s.lockActiveAccount(ctx, tx, input.AccountID)
	if err != nil {
		return CreatedAPIKey{}, err
	}

	created, err := s.insertGeneratedAPIKey(ctx, tx, account.ID, name, scopes, override)
	if err != nil {
		return CreatedAPIKey{}, err
	}
	if err := writeAuditEvent(ctx, tx, AuditEvent{
		ActorAccountID:     input.ActorAccountID,
		ActorConsoleUserID: input.ActorConsoleUserID,
		ActorKind:          auditActorKind(input.ActorConsoleUserID),
		TargetAccountID:    account.ID,
		Action:             "api_key.create",
		Reason:             input.AuditReason,
		Metadata:           map[string]any{"api_key_id": created.ID, "name": created.Name},
	}); err != nil {
		return CreatedAPIKey{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return CreatedAPIKey{}, fmt.Errorf("accounts: commit API key creation: %w", err)
	}
	return created, nil
}

func (s *Store) RotateAPIKey(ctx context.Context, input RotateAPIKeyInput) (CreatedAPIKey, error) {
	if !validUUID(input.AccountID) || !validUUID(input.KeyID) {
		return CreatedAPIKey{}, ErrInvalidAccountID
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CreatedAPIKey{}, fmt.Errorf("accounts: begin rotate API key: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := s.lockActiveAccount(ctx, tx, input.AccountID); err != nil {
		return CreatedAPIKey{}, err
	}

	current, err := scanAPIKey(tx.QueryRow(ctx, `
		SELECT id, account_id, name, scopes, rate_limit_override, created_at, last_used_at, revoked_at
		FROM account_api_keys
		WHERE id = $1 AND account_id = $2 AND revoked_at IS NULL
		FOR UPDATE`, input.KeyID, input.AccountID))
	if err == pgx.ErrNoRows {
		return CreatedAPIKey{}, ErrAPIKeyNotFound
	}
	if err != nil {
		return CreatedAPIKey{}, fmt.Errorf("accounts: lock API key for rotation: %w", err)
	}
	name := current.Name
	if strings.TrimSpace(input.Name) != "" {
		name, err = ValidateAPIKeyName(input.Name)
		if err != nil {
			return CreatedAPIKey{}, err
		}
	}
	scopes := current.Scopes
	if input.Scopes != nil {
		scopes = input.Scopes
	}
	override := current.RateLimitOverride
	if input.RateLimitOverride != nil {
		override = input.RateLimitOverride
	}
	scopes, override, err = normalizeKeySettings(scopes, override)
	if err != nil {
		return CreatedAPIKey{}, err
	}

	if _, err := tx.Exec(ctx, `UPDATE account_api_keys SET revoked_at = now() WHERE id = $1`, current.ID); err != nil {
		return CreatedAPIKey{}, fmt.Errorf("accounts: revoke API key for rotation: %w", err)
	}
	created, err := s.insertGeneratedAPIKey(ctx, tx, input.AccountID, name, scopes, override)
	if err != nil {
		return CreatedAPIKey{}, err
	}
	if err := writeAuditEvent(ctx, tx, AuditEvent{
		ActorAccountID:     input.ActorAccountID,
		ActorConsoleUserID: input.ActorConsoleUserID,
		ActorKind:          auditActorKind(input.ActorConsoleUserID),
		TargetAccountID:    input.AccountID,
		Action:             "api_key.rotate",
		Reason:             input.AuditReason,
		Metadata:           map[string]any{"old_api_key_id": current.ID, "new_api_key_id": created.ID},
	}); err != nil {
		return CreatedAPIKey{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return CreatedAPIKey{}, fmt.Errorf("accounts: commit API key rotation: %w", err)
	}
	return created, nil
}

func (s *Store) RevokeAPIKey(ctx context.Context, input RevokeAPIKeyInput) error {
	if !validUUID(input.AccountID) || !validUUID(input.KeyID) {
		return ErrInvalidAccountID
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("accounts: begin API key revocation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := s.lockAccount(ctx, tx, input.AccountID); err != nil {
		return err
	}
	result, err := tx.Exec(ctx, `
		UPDATE account_api_keys SET revoked_at = now()
		WHERE id = $1 AND account_id = $2 AND revoked_at IS NULL`, input.KeyID, input.AccountID)
	if err != nil {
		return fmt.Errorf("accounts: revoke API key: %w", err)
	}
	if result.RowsAffected() != 1 {
		return ErrAPIKeyNotFound
	}
	if err := writeAuditEvent(ctx, tx, AuditEvent{
		ActorAccountID:     input.ActorAccountID,
		ActorConsoleUserID: input.ActorConsoleUserID,
		ActorKind:          auditActorKind(input.ActorConsoleUserID),
		TargetAccountID:    input.AccountID,
		Action:             "api_key.revoke",
		Reason:             input.AuditReason,
		Metadata:           map[string]any{"api_key_id": input.KeyID},
	}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("accounts: commit API key revocation: %w", err)
	}
	return nil
}

func (s *Store) ListAPIKeys(ctx context.Context, accountID string) ([]APIKey, error) {
	if !validUUID(accountID) {
		return nil, ErrInvalidAccountID
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, account_id, name, scopes, rate_limit_override, created_at, last_used_at, revoked_at
		FROM account_api_keys WHERE account_id = $1 ORDER BY created_at DESC`, accountID)
	if err != nil {
		return nil, fmt.Errorf("accounts: list API keys: %w", err)
	}
	defer rows.Close()
	keys := make([]APIKey, 0)
	for rows.Next() {
		key, err := scanAPIKey(rows)
		if err != nil {
			return nil, fmt.Errorf("accounts: scan API key: %w", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("accounts: list API key rows: %w", err)
	}
	return keys, nil
}

func (s *Store) insertGeneratedAPIKey(ctx context.Context, tx pgx.Tx, accountID, name string, scopes []string, override json.RawMessage) (CreatedAPIKey, error) {
	scopesJSON, err := json.Marshal(scopes)
	if err != nil {
		return CreatedAPIKey{}, fmt.Errorf("accounts: encode API key scopes: %w", err)
	}
	for attempt := 0; attempt < 3; attempt++ {
		rawKey, err := GenerateAPIKey()
		if err != nil {
			return CreatedAPIKey{}, err
		}
		key, err := scanAPIKey(tx.QueryRow(ctx, `
			INSERT INTO account_api_keys (account_id, key_hash, name, scopes, rate_limit_override)
			VALUES ($1, $2, $3, $4::jsonb, NULLIF($5::text, '')::jsonb)
			RETURNING id, account_id, name, scopes, rate_limit_override, created_at, last_used_at, revoked_at`,
			accountID, HashCredential(rawKey), name, scopesJSON, nullableJSON(override)))
		if err == nil {
			return CreatedAPIKey{APIKey: key, RawKey: rawKey}, nil
		}
		if pgErr, ok := err.(*pgconn.PgError); !ok || pgErr.Code != "23505" {
			return CreatedAPIKey{}, fmt.Errorf("accounts: insert API key: %w", err)
		}
	}
	return CreatedAPIKey{}, fmt.Errorf("accounts: API key hash collision after retries")
}

func (s *Store) lockAccount(ctx context.Context, tx pgx.Tx, accountID string) (Account, error) {
	account, err := scanAccount(tx.QueryRow(ctx, `
		SELECT id, console_user_id, plan, daily_quota_limit, status, created_at, updated_at
		FROM accounts WHERE id = $1 FOR UPDATE`, accountID))
	if err == pgx.ErrNoRows {
		return Account{}, ErrAccountNotFound
	}
	if err != nil {
		return Account{}, fmt.Errorf("accounts: lock account: %w", err)
	}
	return account, nil
}

func (s *Store) lockActiveAccount(ctx context.Context, tx pgx.Tx, accountID string) (Account, error) {
	account, err := s.lockAccount(ctx, tx, accountID)
	if err != nil {
		return Account{}, err
	}
	if err := accountStatusError(account.Status); err != nil {
		return Account{}, err
	}
	return account, nil
}

type scanner interface {
	Scan(...any) error
}

func scanAPIKey(row scanner) (APIKey, error) {
	var key APIKey
	var scopesJSON []byte
	var overrideJSON []byte
	if err := row.Scan(&key.ID, &key.AccountID, &key.Name, &scopesJSON, &overrideJSON, &key.CreatedAt, &key.LastUsedAt, &key.RevokedAt); err != nil {
		return APIKey{}, err
	}
	if len(scopesJSON) > 0 {
		if err := json.Unmarshal(scopesJSON, &key.Scopes); err != nil {
			return APIKey{}, fmt.Errorf("decode API key scopes: %w", err)
		}
	}
	key.RateLimitOverride = append(key.RateLimitOverride[:0], overrideJSON...)
	return key, nil
}

func scanResolvedAPIKey(row scanner) (ResolvedAPIKey, error) {
	var resolved ResolvedAPIKey
	var scopesJSON []byte
	var overrideJSON []byte
	if err := row.Scan(
		&resolved.ID, &resolved.AccountID, &resolved.Name, &scopesJSON, &overrideJSON,
		&resolved.CreatedAt, &resolved.LastUsedAt, &resolved.RevokedAt,
		&resolved.Account.ID, &resolved.Account.ConsoleUserID, &resolved.Account.Plan,
		&resolved.Account.DailyQuotaLimit, &resolved.Account.Status, &resolved.Account.CreatedAt,
		&resolved.Account.UpdatedAt,
	); err != nil {
		return ResolvedAPIKey{}, err
	}
	if len(scopesJSON) > 0 {
		if err := json.Unmarshal(scopesJSON, &resolved.Scopes); err != nil {
			return ResolvedAPIKey{}, fmt.Errorf("decode API key scopes: %w", err)
		}
	}
	resolved.RateLimitOverride = append(resolved.RateLimitOverride[:0], overrideJSON...)
	return resolved, nil
}

func normalizeKeySettings(scopes []string, override json.RawMessage) ([]string, json.RawMessage, error) {
	if scopes == nil {
		scopes = []string{}
	}
	if len(scopes) > 32 {
		return nil, nil, fmt.Errorf("accounts: too many API key scopes")
	}
	for index, scope := range scopes {
		scope = strings.TrimSpace(scope)
		if scope == "" || len(scope) > 80 {
			return nil, nil, fmt.Errorf("accounts: invalid API key scope")
		}
		scopes[index] = scope
	}
	if len(override) == 0 || string(override) == "null" {
		return scopes, nil, nil
	}
	var decoded map[string]any
	if err := json.Unmarshal(override, &decoded); err != nil {
		return nil, nil, fmt.Errorf("accounts: invalid API key rate limit override: %w", err)
	}
	normalized, err := json.Marshal(decoded)
	if err != nil {
		return nil, nil, fmt.Errorf("accounts: encode API key rate limit override: %w", err)
	}
	return scopes, normalized, nil
}

func nullableJSON(value json.RawMessage) string {
	if len(value) == 0 {
		return ""
	}
	return string(value)
}

func auditActorKind(consoleUserID string) string {
	if strings.TrimSpace(consoleUserID) != "" {
		return "console_user"
	}
	return "system"
}
