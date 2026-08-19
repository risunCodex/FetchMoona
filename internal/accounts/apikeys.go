package accounts

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ──────────────────────────────────────────────
// API key CRUD
// ──────────────────────────────────────────────

// ResolveAPIKey resolves a raw client credential to its active user-bound
// key. The key is hashed before the query; raw credentials are never persisted.
// This is a read-only indexed lookup on the unique key_hash index. Successful
// resolutions do NOT mutate last_used_at; the last-seen coalescer flushes
// bounded batches out of band so authentication stays free of per-request
// write amplification.
func (s *Store) ResolveAPIKey(ctx context.Context, rawKey string) (ResolvedAPIKey, error) {
	if !validRawAPIKey(rawKey) {
		return ResolvedAPIKey{}, ErrInvalidAPIKey
	}
	keyHash := HashCredential(rawKey)
	resolved, err := scanResolvedAPIKey(s.pool.QueryRow(ctx, `
		SELECT key.id, key.user_id, key.name, key.scopes, key.rate_limit_override,
		       key.created_at, key.last_used_at, key.revoked_at,
		       u.id, u.email, u.username, u.role, u.plan, u.daily_quota_limit,
		       u.status, u.session_version, u.security_changed_at, u.created_at, u.updated_at
		FROM user_api_keys AS key
		JOIN users AS u ON u.id = key.user_id
		WHERE key.key_hash = $1
		  AND key.revoked_at IS NULL
		  AND u.status = 'active'`, keyHash))
	if err == nil {
		if statusErr := userStatusError(resolved.User.Status); statusErr != nil {
			return ResolvedAPIKey{}, statusErr
		}
		return resolved, nil
	}
	if err != pgx.ErrNoRows {
		return ResolvedAPIKey{}, fmt.Errorf("accounts: resolve API key: %w", err)
	}

	var revoked bool
	var status UserStatus
	err = s.pool.QueryRow(ctx, `
		SELECT key.revoked_at IS NOT NULL, u.status
		FROM user_api_keys AS key
		JOIN users AS u ON u.id = key.user_id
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
	if statusErr := userStatusError(status); statusErr != nil {
		return ResolvedAPIKey{}, statusErr
	}
	return ResolvedAPIKey{}, ErrInvalidAPIKey
}

func (s *Store) CreateAPIKey(ctx context.Context, input CreateAPIKeyInput) (CreatedAPIKey, error) {
	if !validUUID(input.UserID) {
		return CreatedAPIKey{}, ErrInvalidUserID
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
	user, err := lockActiveUser(ctx, tx, tx, input.UserID)
	if err != nil {
		return CreatedAPIKey{}, err
	}
	limit := APIKeyLimit(user.Plan)
	if limit <= 0 {
		return CreatedAPIKey{}, ErrAPIKeyNotAllowed
	}
	var active int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM user_api_keys WHERE user_id = $1 AND revoked_at IS NULL`, user.ID).Scan(&active); err != nil {
		return CreatedAPIKey{}, fmt.Errorf("accounts: count active API keys: %w", err)
	}
	if active >= limit {
		return CreatedAPIKey{}, ErrAPIKeyLimitReached
	}

	created, err := insertGeneratedAPIKey(ctx, tx, user.ID, name, scopes, override)
	if err != nil {
		return CreatedAPIKey{}, err
	}
	if err := writeAuditEvent(ctx, tx, AuditEvent{
		ActorUserID:  input.ActorUserID,
		ActorKind:    auditActorKind(input.ActorUserID),
		TargetUserID: user.ID,
		Action:       "api_key.create",
		Reason:       input.AuditReason,
		Metadata:     map[string]any{"api_key_id": created.ID, "name": created.Name},
	}); err != nil {
		return CreatedAPIKey{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return CreatedAPIKey{}, fmt.Errorf("accounts: commit API key creation: %w", err)
	}
	return created, nil
}

func (s *Store) RotateAPIKey(ctx context.Context, input RotateAPIKeyInput) (CreatedAPIKey, error) {
	if !validUUID(input.UserID) || !validUUID(input.KeyID) {
		return CreatedAPIKey{}, ErrInvalidUserID
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CreatedAPIKey{}, fmt.Errorf("accounts: begin rotate API key: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := lockActiveUser(ctx, tx, tx, input.UserID); err != nil {
		return CreatedAPIKey{}, err
	}

	current, err := scanAPIKey(tx.QueryRow(ctx, `
		SELECT id, user_id, name, scopes, rate_limit_override, created_at, last_used_at, revoked_at
		FROM user_api_keys
		WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL
		FOR UPDATE`, input.KeyID, input.UserID))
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

	if _, err := tx.Exec(ctx, `UPDATE user_api_keys SET revoked_at = now() WHERE id = $1`, current.ID); err != nil {
		return CreatedAPIKey{}, fmt.Errorf("accounts: revoke API key for rotation: %w", err)
	}
	created, err := insertGeneratedAPIKey(ctx, tx, input.UserID, name, scopes, override)
	if err != nil {
		return CreatedAPIKey{}, err
	}
	if err := writeAuditEvent(ctx, tx, AuditEvent{
		ActorUserID:  input.ActorUserID,
		ActorKind:    auditActorKind(input.ActorUserID),
		TargetUserID: input.UserID,
		Action:       "api_key.rotate",
		Reason:       input.AuditReason,
		Metadata:     map[string]any{"old_api_key_id": current.ID, "new_api_key_id": created.ID},
	}); err != nil {
		return CreatedAPIKey{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return CreatedAPIKey{}, fmt.Errorf("accounts: commit API key rotation: %w", err)
	}
	return created, nil
}

func (s *Store) RevokeAPIKey(ctx context.Context, input RevokeAPIKeyInput) error {
	if !validUUID(input.UserID) || !validUUID(input.KeyID) {
		return ErrInvalidUserID
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("accounts: begin API key revocation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := lockUser(ctx, tx, input.UserID); err != nil {
		return err
	}
	result, err := tx.Exec(ctx, `
		UPDATE user_api_keys SET revoked_at = now()
		WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`, input.KeyID, input.UserID)
	if err != nil {
		return fmt.Errorf("accounts: revoke API key: %w", err)
	}
	if result.RowsAffected() != 1 {
		return ErrAPIKeyNotFound
	}
	if err := writeAuditEvent(ctx, tx, AuditEvent{
		ActorUserID:  input.ActorUserID,
		ActorKind:    auditActorKind(input.ActorUserID),
		TargetUserID: input.UserID,
		Action:       "api_key.revoke",
		Reason:       input.AuditReason,
		Metadata:     map[string]any{"api_key_id": input.KeyID},
	}); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("accounts: commit API key revocation: %w", err)
	}
	return nil
}

func (s *Store) ListAPIKeys(ctx context.Context, userID string) ([]APIKey, error) {
	if !validUUID(userID) {
		return nil, ErrInvalidUserID
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, name, scopes, rate_limit_override, created_at, last_used_at, revoked_at
		FROM user_api_keys WHERE user_id = $1 ORDER BY created_at DESC`, userID)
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

// ──────────────────────────────────────────────
// Internal helpers
// ──────────────────────────────────────────────

func insertGeneratedAPIKey(ctx context.Context, tx pgx.Tx, userID, name string, scopes []string, override json.RawMessage) (CreatedAPIKey, error) {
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
			INSERT INTO user_api_keys (user_id, key_hash, name, scopes, rate_limit_override)
			VALUES ($1, $2, $3, $4::jsonb, NULLIF($5::text, '')::jsonb)
			RETURNING id, user_id, name, scopes, rate_limit_override, created_at, last_used_at, revoked_at`,
			userID, HashCredential(rawKey), name, scopesJSON, nullableJSON(override)))
		if err == nil {
			return CreatedAPIKey{APIKey: key, RawKey: rawKey}, nil
		}
		if pgErr, ok := err.(*pgconn.PgError); !ok || pgErr.Code != "23505" {
			return CreatedAPIKey{}, fmt.Errorf("accounts: insert API key: %w", err)
		}
	}
	return CreatedAPIKey{}, fmt.Errorf("accounts: API key hash collision after retries")
}

func lockUser(ctx context.Context, tx pgx.Tx, userID string) (User, error) {
	user, err := scanUser(tx.QueryRow(ctx, `
		SELECT id, email, username, password_hash, role, plan, daily_quota_limit, status,
		       session_version, security_changed_at, created_at, updated_at
		FROM users WHERE id = $1 FOR UPDATE`, userID))
	if err == pgx.ErrNoRows {
		return User{}, ErrUserNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("accounts: lock user: %w", err)
	}
	return user, nil
}

func lockActiveUser(ctx context.Context, db queryRower, tx pgx.Tx, userID string) (User, error) {
	user, err := lockUser(ctx, tx, userID)
	if err != nil {
		return User{}, err
	}
	if err := userStatusError(user.Status); err != nil {
		return User{}, err
	}
	return user, nil
}

func scanAPIKey(row scanner) (APIKey, error) {
	var key APIKey
	var scopesJSON []byte
	var overrideJSON []byte
	if err := row.Scan(&key.ID, &key.UserID, &key.Name, &scopesJSON, &overrideJSON, &key.CreatedAt, &key.LastUsedAt, &key.RevokedAt); err != nil {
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
		&resolved.ID, &resolved.UserID, &resolved.Name, &scopesJSON, &overrideJSON,
		&resolved.CreatedAt, &resolved.LastUsedAt, &resolved.RevokedAt,
		&resolved.User.ID, &resolved.User.Email, &resolved.User.Username,
		&resolved.User.Role, &resolved.User.Plan, &resolved.User.DailyQuotaLimit,
		&resolved.User.Status, &resolved.User.SessionVersion, &resolved.User.SecurityChangedAt,
		&resolved.User.CreatedAt, &resolved.User.UpdatedAt,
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

func auditActorKind(auditorUserID string) string {
	if strings.TrimSpace(auditorUserID) != "" {
		return "user"
	}
	return "system"
}

// ──────────────────────────────────────────────
// Last-seen write coalescer
// ──────────────────────────────────────────────

// APIKeyLastSeenCoalescer bounds writes to user_api_keys.last_used_at by
// deduplicating key IDs in memory and writing timestamps in periodic batches.
type APIKeyLastSeenCoalescer struct {
	store     *Store
	interval  time.Duration
	precision time.Duration
	capacity  int

	mu      sync.Mutex
	pending map[string]time.Time
	closed  bool
}

// APIKeyCoalescerConfig configures the last-seen write coalescer.
type APIKeyCoalescerConfig struct {
	Interval  time.Duration
	Precision time.Duration
	Capacity  int
}

func (c APIKeyCoalescerConfig) withDefaults() APIKeyCoalescerConfig {
	if c.Interval <= 0 {
		c.Interval = 5 * time.Second
	}
	if c.Precision <= 0 {
		c.Precision = time.Minute
	}
	if c.Capacity <= 0 {
		c.Capacity = 2048
	}
	return c
}

// NewAPIKeyLastSeenCoalescer creates a bounded last-seen coalescer.
func NewAPIKeyLastSeenCoalescer(store *Store, cfg APIKeyCoalescerConfig) *APIKeyLastSeenCoalescer {
	resolved := cfg.withDefaults()
	return &APIKeyLastSeenCoalescer{
		store:     store,
		interval:  resolved.Interval,
		precision: resolved.Precision,
		capacity:  resolved.Capacity,
		pending:   make(map[string]time.Time),
	}
}

// Touch records an API key usage. If the pending buffer is at capacity, the
// update is dropped to avoid blocking authentication or allocating unbounded memory.
func (c *APIKeyLastSeenCoalescer) Touch(keyID string) {
	if c == nil || keyID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	if len(c.pending) >= c.capacity {
		return
	}
	c.pending[keyID] = time.Now().UTC()
}

// Flush writes every currently pending last-seen timestamp to PostgreSQL.
func (c *APIKeyLastSeenCoalescer) Flush(ctx context.Context) (int, error) {
	if c == nil || c.store == nil {
		return 0, nil
	}
	c.mu.Lock()
	if len(c.pending) == 0 {
		c.mu.Unlock()
		return 0, nil
	}
	batch := c.pending
	c.pending = make(map[string]time.Time, len(batch))
	c.mu.Unlock()

	ids := make([]uuid.UUID, 0, len(batch))
	for idStr := range batch {
		if u, err := uuid.Parse(idStr); err == nil {
			ids = append(ids, u)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}

	now := time.Now().UTC()
	staleBefore := now.Add(-c.precision)
	tag, err := c.store.pool.Exec(ctx, `
		UPDATE user_api_keys
		SET last_used_at = $1
		WHERE id = ANY($2)
		  AND (last_used_at IS NULL OR last_used_at < $3)
	`, now, ids, staleBefore)
	if err != nil {
		return 0, fmt.Errorf("accounts: flush api-key last-seen batch: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// Start begins the background coalescing loop until ctx is cancelled.
func (c *APIKeyLastSeenCoalescer) Start(ctx context.Context) {
	if c == nil {
		return
	}
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, _ = c.Flush(shutdownCtx)
			cancel()
			return
		case <-ticker.C:
			_, _ = c.Flush(ctx)
		}
	}
}

// Close marks the coalescer as closed and flushes remaining pending items.
func (c *APIKeyLastSeenCoalescer) Close(ctx context.Context) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	_, err := c.Flush(ctx)
	return err
}
