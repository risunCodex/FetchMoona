package accounts

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostgresMigrationsAndGlobalQuota(t *testing.T) {
	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		t.Skip("DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := NewPool(ctx, databaseURL)
	require.NoError(t, err)
	defer pool.Close()
	store, err := NewStore(pool, Options{})
	require.NoError(t, err)

	var consoleUsersExists bool
	err = pool.QueryRow(ctx, `SELECT to_regclass('public.console_users') IS NOT NULL`).Scan(&consoleUsersExists)
	require.NoError(t, err)
	if !consoleUsersExists {
		err = store.RunMigrations(ctx)
		require.ErrorIs(t, err, ErrConsoleUsersMissing)
		t.Skip("console_users migration is absent; schema safety was verified")
	}
	require.NoError(t, store.RunMigrations(ctx))

	var freeEntitlement int
	require.NoError(t, pool.QueryRow(ctx, `SELECT daily_quota_limit FROM account_entitlement_policies WHERE plan = 'free'`).Scan(&freeEntitlement))
	assert.Equal(t, 25, freeEntitlement)

	consoleUserID := uuid.NewString()
	accountID := uuid.NewString()
	email := fmt.Sprintf("accounts-integration-%s@example.invalid", uuid.NewString())
	username := "accounts_" + uuid.NewString()
	_, err = pool.Exec(ctx, `
		INSERT INTO console_users (id, email, username, password_hash, role)
		VALUES ($1, $2, $3, 'integration-only', 'free')`, consoleUserID, email, username)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM accounts WHERE id = $1`, accountID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM console_users WHERE id = $1`, consoleUserID)
	})
	_, err = pool.Exec(ctx, `
		INSERT INTO accounts (id, console_user_id, daily_quota_limit)
		VALUES ($1, $2, 10)`, accountID, consoleUserID)
	require.NoError(t, err)

	web, err := store.Consume(ctx, ConsumeInput{AccountID: accountID, Channel: ChannelWeb, Operation: "extract"})
	require.NoError(t, err)
	assert.True(t, web.Allowed)
	assert.Equal(t, 1, web.Used)
	assert.Equal(t, 9, web.Remaining)

	api, err := store.Consume(ctx, ConsumeInput{AccountID: accountID, Channel: ChannelAPI, Operation: "download"})
	require.NoError(t, err)
	assert.True(t, api.Allowed)
	assert.Equal(t, 2, api.Used)
	assert.Equal(t, 8, api.Remaining)

	for range 8 {
		allowed, consumeErr := store.Consume(ctx, ConsumeInput{AccountID: accountID, Channel: ChannelTelegram, Operation: "extract"})
		require.NoError(t, consumeErr)
		assert.True(t, allowed.Allowed)
	}
	denied, err := store.Consume(ctx, ConsumeInput{AccountID: accountID, Channel: ChannelTelegram, Operation: "extract"})
	require.ErrorIs(t, err, ErrQuotaExceeded)
	assert.False(t, denied.Allowed)
	assert.Equal(t, 10, denied.Used)

	var total, webUsed, apiUsed, telegramUsed int
	err = pool.QueryRow(ctx, `
		SELECT total_used, web_used, api_used, telegram_used
		FROM account_daily_usage WHERE account_id = $1
		ORDER BY usage_date DESC LIMIT 1`, accountID).Scan(&total, &webUsed, &apiUsed, &telegramUsed)
	require.NoError(t, err)
	assert.Equal(t, 10, total)
	assert.Equal(t, 1, webUsed)
	assert.Equal(t, 1, apiUsed)
	assert.Equal(t, 8, telegramUsed)
	assert.Equal(t, total, webUsed+apiUsed+telegramUsed)

	guestHash := HashCredential("api:203.0.113.99")
	for use := range 20 {
		guest, consumeErr := store.ConsumeGuest(ctx, GuestConsumeInput{Channel: ChannelAPI, IdentityHash: guestHash, Operation: "download"})
		require.NoError(t, consumeErr)
		assert.True(t, guest.Allowed)
		assert.Equal(t, use+1, guest.Used)
		assert.Equal(t, "guest", guest.Plan)
		assert.Equal(t, 20, guest.Limit)
	}
	guestDenied, err := store.ConsumeGuest(ctx, GuestConsumeInput{Channel: ChannelAPI, IdentityHash: guestHash, Operation: "download"})
	require.ErrorIs(t, err, ErrQuotaExceeded)
	assert.False(t, guestDenied.Allowed)
	assert.Equal(t, 20, guestDenied.Used)
	assert.Equal(t, 20, guestDenied.Limit)
}
