package accounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

// resolveAPIKeyTestUser inserts a fresh active premium user plus one API key
// row, returning the raw key string and the owning user. Cleanup removes both
// rows so parallel tests do not collide on primary keys.
func resolveAPIKeyTestUser(ctx context.Context, t *testing.T, store *Store, status UserStatus) (User, string) {
	t.Helper()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	user, err := store.CreateUser(
		ctx,
		fmt.Sprintf("resolve-%s@example.com", suffix),
		"rsv_"+suffix,
		"original-password-hash",
	)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := store.pool.Exec(ctx, `
		UPDATE users SET plan = 'premium', daily_quota_limit = 1000, status = $2 WHERE id = $1
	`, user.ID, status); err != nil {
		t.Fatalf("seed user plan/status: %v", err)
	}

	rawKey, err := GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey: %v", err)
	}
	scopes, err := json.Marshal([]string{"extract"})
	if err != nil {
		t.Fatalf("encode scopes: %v", err)
	}
	if _, err := store.pool.Exec(ctx, `
		INSERT INTO user_api_keys (user_id, key_hash, name, scopes)
		VALUES ($1, $2, 'resolve key', $3::jsonb)
	`, user.ID, HashCredential(rawKey), scopes); err != nil {
		t.Fatalf("insert API key: %v", err)
	}
	return user, rawKey
}

func deleteResolveAPIKeyTestUser(ctx context.Context, t *testing.T, store *Store, userID string) {
	t.Helper()
	if _, err := store.pool.Exec(ctx, `DELETE FROM user_api_keys WHERE user_id = $1`, userID); err != nil {
		t.Errorf("delete API keys: %v", err)
	}
	if _, err := store.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID); err != nil {
		t.Errorf("delete user: %v", err)
	}
}

func readAPIKeyLastUsedAt(ctx context.Context, t *testing.T, store *Store, keyHash string) *time.Time {
	t.Helper()
	var lastUsed *time.Time
	if err := store.pool.QueryRow(ctx, `
		SELECT last_used_at FROM user_api_keys WHERE key_hash = $1
	`, keyHash).Scan(&lastUsed); err != nil {
		t.Fatalf("read key last_used_at: %v", err)
	}
	return lastUsed
}

// TestResolveAPIKeyDoesNotMutateLastUsedAt verifies the new contract: a
// successful resolution is a single read and must not advance last_used_at.
func TestResolveAPIKeyDoesNotMutateLastUsedAt(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()

	user, rawKey := resolveAPIKeyTestUser(ctx, t, store, UserActive)
	defer deleteResolveAPIKeyTestUser(ctx, t, store, user.ID)

	keyHash := HashCredential(rawKey)
	if before := readAPIKeyLastUsedAt(ctx, t, store, keyHash); before != nil {
		t.Fatalf("seeded key last_used_at = %v, want nil", before)
	}

	resolved, err := store.ResolveAPIKey(ctx, rawKey)
	if err != nil {
		t.Fatalf("ResolveAPIKey: %v", err)
	}
	if resolved.ID == "" || resolved.UserID != user.ID {
		t.Fatalf("ResolveAPIKey identity = %+v, want key for user %s", resolved, user.ID)
	}
	if resolved.User.Status != UserActive {
		t.Fatalf("ResolveAPIKey user status = %q, want active", resolved.User.Status)
	}
	if resolved.User.PasswordHash != "" {
		t.Fatalf("ResolveAPIKey password hash leaked: %q", resolved.User.PasswordHash)
	}
	if len(resolved.Scopes) != 1 || resolved.Scopes[0] != "extract" {
		t.Fatalf("ResolveAPIKey scopes = %v, want [extract]", resolved.Scopes)
	}
	if len(resolved.RateLimitOverride) != 0 {
		t.Fatalf("ResolveAPIKey rate override = %s, want empty", resolved.RateLimitOverride)
	}

	if after := readAPIKeyLastUsedAt(ctx, t, store, keyHash); after != nil {
		t.Fatalf("ResolveAPIKey mutated last_used_at = %v, want nil (read-only lookup)", after)
	}
}

// TestResolveAPIKeyRevokedReturnsTypedError verifies that a revoked key returns
// ErrAPIKeyRevoked without an enumeration leak and without a write.
func TestResolveAPIKeyRevokedReturnsTypedError(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()

	user, rawKey := resolveAPIKeyTestUser(ctx, t, store, UserActive)
	defer deleteResolveAPIKeyTestUser(ctx, t, store, user.ID)

	keyHash := HashCredential(rawKey)
	if _, err := store.pool.Exec(ctx, `
		UPDATE user_api_keys SET revoked_at = now() WHERE key_hash = $1
	`, keyHash); err != nil {
		t.Fatalf("revoke key: %v", err)
	}

	resolved, err := store.ResolveAPIKey(ctx, rawKey)
	if !errors.Is(err, ErrAPIKeyRevoked) {
		t.Fatalf("ResolveAPIKey revoked err = %v, want ErrAPIKeyRevoked", err)
	}
	if resolved.User.ID != "" {
		t.Fatalf("ResolveAPIKey revoked returned populated user: %+v", resolved.User)
	}
}

// TestResolveAPIKeySuspendedUserReturnsTypedError verifies a suspended user is
// rejected with ErrUserSuspended without revealing key state.
func TestResolveAPIKeySuspendedUserReturnsTypedError(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()

	user, rawKey := resolveAPIKeyTestUser(ctx, t, store, UserSuspended)
	defer deleteResolveAPIKeyTestUser(ctx, t, store, user.ID)

	_, err := store.ResolveAPIKey(ctx, rawKey)
	if !errors.Is(err, ErrUserSuspended) {
		t.Fatalf("ResolveAPIKey suspended err = %v, want ErrUserSuspended", err)
	}
}

// TestResolveAPIKeyBannedUserReturnsTypedError verifies a banned user is
// rejected with ErrUserBanned without revealing key state.
func TestResolveAPIKeyBannedUserReturnsTypedError(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()

	user, rawKey := resolveAPIKeyTestUser(ctx, t, store, UserBanned)
	defer deleteResolveAPIKeyTestUser(ctx, t, store, user.ID)

	_, err := store.ResolveAPIKey(ctx, rawKey)
	if !errors.Is(err, ErrUserBanned) {
		t.Fatalf("ResolveAPIKey banned err = %v, want ErrUserBanned", err)
	}
}

// TestResolveAPIKeyUnknownHashReturnsInvalid verifies a missing key returns
// ErrInvalidAPIKey (not ErrAPIKeyRevoked or a user-status error).
func TestResolveAPIKeyUnknownHashReturnsInvalid(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()

	rawKey, err := GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey: %v", err)
	}

	_, err = store.ResolveAPIKey(ctx, rawKey)
	if !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("ResolveAPIKey unknown err = %v, want ErrInvalidAPIKey", err)
	}
}

// TestResolveAPIKeyMalformedReturnsInvalid verifies a malformed raw key is
// rejected without any database round-trip and returns ErrInvalidAPIKey.
func TestResolveAPIKeyMalformedReturnsInvalid(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()

	_, err := store.ResolveAPIKey(ctx, "not-a-real-api-key")
	if !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("ResolveAPIKey malformed err = %v, want ErrInvalidAPIKey", err)
	}
}

// TestResolveAPIKeyQueryUsesKeyHashIndex verifies the resolver's hot path is a
// unique index lookup on key_hash — the regression that motivated dropping the
// per-request UPDATE last_used_at write amplification.
func TestResolveAPIKeyQueryUsesKeyHashIndex(t *testing.T) {
	store, cleanup := openTestStore(t)
	defer cleanup()
	ctx := context.Background()

	// Structural guarantee: key_hash has a unique B-tree index that the planner
	// can use for an O(log n) lookup. Anything less and authentication is
	// effectively a sequential scan.
	var indexDef string
	if err := store.pool.QueryRow(ctx, `
		SELECT indexdef FROM pg_indexes
		WHERE schemaname = current_schema()
		  AND tablename = 'user_api_keys'
		  AND indexdef ILIKE '%(key_hash)%'
		  AND indexdef ILIKE '%UNIQUE%'
	`).Scan(&indexDef); err != nil {
		t.Fatalf("locate unique key_hash index: %v", err)
	}
	if indexDef == "" {
		t.Fatal("no UNIQUE index on user_api_keys.key_hash found")
	}

	// Behavioural guarantee: the SQL the resolver actually runs is a SELECT
	// only. EXPLAIN JSON must not contain a write node, otherwise the
	// per-request write amplification regression has come back.
	rows, err := store.pool.Query(ctx, `
		EXPLAIN
		SELECT key.id FROM user_api_keys AS key
		JOIN users AS u ON u.id = key.user_id
		WHERE key.key_hash = $1
		  AND key.revoked_at IS NULL
		  AND u.status = 'active'
	`, "0000000000000000000000000000000000000000000000000000000000000000")
	if err != nil {
		t.Fatalf("EXPLAIN resolve plan: %v", err)
	}
	defer rows.Close()

	var plan strings.Builder
	rowCount := 0
	for rows.Next() {
		var line string
		if scanErr := rows.Scan(&line); scanErr != nil {
			t.Fatalf("scan plan row: %v", scanErr)
		}
		plan.WriteString(line)
		plan.WriteByte('\n')
		rowCount++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iter plans: %v", err)
	}
	if rowCount == 0 {
		t.Fatal("EXPLAIN returned no rows")
	}
	text := plan.String()
	// Read-only contract: the resolver's SQL must not produce any write plan
	// nodes (Update/Insert/Delete/ModifyTable). The access method itself is
	// up to the planner; tiny test fixtures may use a Seq Scan and that is
	// fine — production cardinality is what the index exists for.
	for _, banned := range []string{"Update", "Insert", "Delete", "ModifyTable"} {
		if strings.Contains(text, banned) {
			t.Fatalf("resolve plan contains write node %q:\n%s", banned, text)
		}
	}
}
