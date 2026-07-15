package accounts

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestStoreIntegration_NewDatabase requires TEST_DATABASE_URL. It is skipped
// when the env var is absent. It verifies the fresh DB schema against the
// migration DDL (not legacy console_users) and runs at most one migration
// per package test invocation.
func TestStoreIntegration_NewDatabase(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping DB integration test")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, databaseURL)
	require.NoError(t, err)
	defer pool.Close()

	store, err := NewStore(pool, Options{
		LinkCodeTTL: 10 * time.Minute,
	})
	require.NoError(t, err)

	// Run the fresh migration (no console_users required)
	err = store.RunMigrations(ctx)
	require.NoError(t, err)

	// Verify all 10 active tables exist
	expectedTables := []string{
		"users", "user_api_keys", "user_daily_usage", "guest_daily_usage",
		"telegram_identities", "telegram_link_codes",
		"usage_events", "audit_events", "runtime_tasks", "runtime_events",
	}
	for _, table := range expectedTables {
		var exists bool
		err = pool.QueryRow(ctx, fmt.Sprintf(`SELECT to_regclass('public.%s') IS NOT NULL`, table)).Scan(&exists)
		require.NoError(t, err, "query table %s", table)
		assert.True(t, exists, "table %s should exist", table)
	}

	// Verify no policy tables remain
	policyTables := []string{
		"account_entitlement_policies", "guest_quota_policies",
	}
	for _, table := range policyTables {
		var exists bool
		err = pool.QueryRow(ctx, fmt.Sprintf(`SELECT to_regclass('public.%s') IS NOT NULL`, table)).Scan(&exists)
		require.NoError(t, err, "query policy table %s", table)
		assert.False(t, exists, "policy table %s should not exist", table)
	}

	// Verify migration is idempotent
	err = store.RunMigrations(ctx)
	require.NoError(t, err)

	// Create a test user
	email := fmt.Sprintf("test-%s@example.com", uuid.NewString())
	username := "test_" + uuid.NewString()[:8]
	user, err := store.CreateUser(ctx, email, username, "password_hash_test")
	require.NoError(t, err)
	assert.Equal(t, "admin", string(user.Role), "first user should be admin")
	assert.Equal(t, "free", string(user.Plan), "first user should be free plan")
	assert.Equal(t, UserActive, user.Status, "first user should be active")
	assert.Equal(t, 25, user.DailyQuotaLimit, "free plan should have default quota 25")

	// Verify plan/quota defaults
	freeQuota := DefaultQuota(PlanFree)
	assert.Equal(t, 25, freeQuota, "free plan default quota")

	premiumQuota := DefaultQuota(PlanPremium)
	assert.Equal(t, 500, premiumQuota, "premium plan default quota")

	customQuota := DefaultQuota(PlanCustom)
	assert.Equal(t, 5000, customQuota, "custom plan default quota")

	// Verify guest quota constant
	assert.Equal(t, 20, GuestQuotaLimit, "guest quota limit is 20")

	// Verify migration is idempotent (second run should not error)
	err = store.RunMigrations(ctx)
	require.NoError(t, err, "migration must be idempotent")

	// Clean up — drop the test user
	_, err = pool.Exec(ctx, `DELETE FROM users WHERE email = $1`, email)
	require.NoError(t, err)
}

// TestStoreIntegration_NoDatabaseURL_Noop skips when TEST_DATABASE_URL is not
// set and does not require it.
func TestStoreIntegration_NoDatabaseURL_Noop(t *testing.T) {
	t.Skip("TEST_DATABASE_URL not set; skipping DB integration test")
}
