package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"fetchmoona/internal/accounts"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWebhookAccountQuotaIntegration runs the complete local Telegram ingress
// chain with real PostgreSQL and Redis. It deliberately replaces only Bot API
// delivery, so it neither needs nor mutates a real Telegram webhook.
func TestWebhookAccountQuotaIntegration(t *testing.T) {
	databaseURL := os.Getenv("DATABASE_URL")
	redisURL := os.Getenv("TELEGRAM_REDIS_URL")
	if redisURL == "" {
		redisURL = os.Getenv("REDIS_URL")
	}
	if databaseURL == "" || redisURL == "" {
		t.Skip("DATABASE_URL and TELEGRAM_REDIS_URL (or REDIS_URL) are required")
	}

	ctx := context.Background()
	pool, err := accounts.NewPool(ctx, databaseURL)
	require.NoError(t, err)
	defer pool.Close()
	store, err := accounts.NewStore(pool, accounts.Options{})
	require.NoError(t, err)
	require.NoError(t, store.RunMigrations(ctx))

	consoleUserID := uuid.NewString()
	linkedUserID := time.Now().UnixNano()
	guestUserID := linkedUserID + 1
	email := fmt.Sprintf("telegram-integration-%s@example.invalid", uuid.NewString())
	username := "telegram_" + uuid.NewString()
	_, err = pool.Exec(ctx, `
		INSERT INTO console_users (id, email, username, password_hash, role)
		VALUES ($1, $2, $3, 'integration-only', 'free')`, consoleUserID, email, username)
	require.NoError(t, err)
	account, err := store.ResolveConsoleUser(ctx, consoleUserID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `UPDATE accounts SET daily_quota_limit = 3 WHERE id = $1`, account.ID)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM telegram_identities WHERE telegram_id IN ($1, $2)`, linkedUserID, guestUserID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM accounts WHERE id = $1`, account.ID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM console_users WHERE id = $1`, consoleUserID)
	})

	guests, err := NewRedisGuestQuotaStore(ctx, redisURL, 2)
	require.NoError(t, err)
	defer guests.Close()
	for _, telegramID := range []int64{linkedUserID, guestUserID} {
		key, _, _ := guests.keyAndReset(telegramID)
		require.NoError(t, guests.client.Del(ctx, key).Err())
	}

	quotaAdapter, err := NewAccountQuotaAdapter(store, guests)
	require.NoError(t, err)
	callbacks, err := NewDevelopmentCallbackStore(EnvironmentDevelopment, time.Minute)
	require.NoError(t, err)
	messenger := &recordingMessenger{}
	dispatcher, err := NewCommandDispatcher(quotaAdapter, deliveryMedia{}, messenger, callbacks)
	require.NoError(t, err)
	webhook, err := NewWebhookHandler("telegram-integration-secret", 32<<10, dispatcher)
	require.NoError(t, err)

	// An unlinked /status establishes the bounded Redis guest identity.
	sendTelegramWebhook(t, webhook, telegramMessageUpdate(1, guestUserID, "/status"))
	require.NotEmpty(t, messenger.messages)
	assert.Contains(t, messenger.messages[len(messenger.messages)-1], "Guest account")

	issued, err := store.IssueTelegramLinkCode(ctx, accounts.IssueTelegramLinkCodeInput{AccountID: account.ID})
	require.NoError(t, err)
	sendTelegramWebhook(t, webhook, telegramMessageUpdate(2, linkedUserID, "/link "+issued.Code))
	require.NotEmpty(t, messenger.messages)
	assert.Equal(t, localized(LocaleEnglish, copyLinkSuccess), messenger.messages[len(messenger.messages)-1])

	// The same proof must be atomically consumed exactly once.
	sendTelegramWebhook(t, webhook, telegramMessageUpdate(3, linkedUserID, "/link "+issued.Code))
	assert.Equal(t, localized(LocaleEnglish, copyLinkReplay), messenger.messages[len(messenger.messages)-1])

	sendTelegramWebhook(t, webhook, telegramMessageUpdate(4, linkedUserID, "/status"))
	assert.Contains(t, messenger.messages[len(messenger.messages)-1], "Linked account")

	// Web and Telegram both charge the same PostgreSQL account allowance.
	webUse, err := store.Consume(ctx, accounts.ConsumeInput{AccountID: account.ID, Channel: accounts.ChannelWeb, Operation: "extract"})
	require.NoError(t, err)
	assert.Equal(t, 2, webUse.Remaining)
	sendTelegramWebhook(t, webhook, telegramMessageUpdate(5, linkedUserID, "/dl https://example.invalid/post"))
	usage, err := store.GetDailyUsage(ctx, account.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, usage.TotalUsed)
	assert.Equal(t, 1, usage.Remaining)

	// A different unlinked user remains bounded by the Redis guest policy.
	sendTelegramWebhook(t, webhook, telegramMessageUpdate(6, guestUserID, "/dl https://example.invalid/post"))
	guestQuota, err := guests.Status(ctx, guestUserID)
	require.NoError(t, err)
	assert.Equal(t, 1, guestQuota.Remaining)
}

func telegramMessageUpdate(updateID, telegramUserID int64, text string) Update {
	return Update{
		UpdateID: updateID,
		Message: &Message{
			MessageID: updateID,
			From:      &User{ID: telegramUserID, LanguageCode: "en"},
			Chat:      Chat{ID: telegramUserID},
			Text:      text,
		},
	}
}

func sendTelegramWebhook(t *testing.T, webhook http.Handler, update Update) {
	t.Helper()
	body, err := json.Marshal(update)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/webhook/telegram", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(telegramSecretHeader, "telegram-integration-secret")
	rec := httptest.NewRecorder()
	webhook.ServeHTTP(rec, req)
	require.Equal(t, http.StatusNoContent, rec.Code, strings.TrimSpace(rec.Body.String()))
}
