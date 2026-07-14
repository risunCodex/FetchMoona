package accounts

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCostForOperationUsesSharedPolicy(t *testing.T) {
	t.Parallel()

	for operation, want := range map[string]int{
		"extract":  1,
		"download": 1,
		"merge":    0,
		"convert":  12,
	} {
		got, err := CostForOperation(operation)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	_, err := CostForOperation("thumbnail")
	assert.ErrorIs(t, err, ErrInvalidOperation)
}

func TestValidateConsumeInputDerivesCostAndRejectsOverride(t *testing.T) {
	t.Parallel()

	accountID := uuid.NewString()
	input, err := ValidateConsumeInput(ConsumeInput{
		AccountID: accountID,
		Channel:   ChannelAPI,
		Operation: " DOWNLOAD ",
	})
	require.NoError(t, err)
	assert.Equal(t, "download", input.Operation)
	assert.Equal(t, 1, input.Cost)

	_, err = ValidateConsumeInput(ConsumeInput{
		AccountID: accountID,
		Channel:   ChannelAPI,
		Operation: "download",
		Cost:      2,
	})
	assert.ErrorIs(t, err, ErrInvalidCost)

	_, err = ValidateConsumeInput(ConsumeInput{AccountID: "not-a-uuid", Channel: ChannelWeb, Operation: "extract"})
	assert.ErrorIs(t, err, ErrInvalidAccountID)
}

func TestCredentialGeneratorsAndValidation(t *testing.T) {
	t.Parallel()

	key, err := GenerateAPIKey()
	require.NoError(t, err)
	assert.Len(t, key, 64)
	assert.True(t, validRawAPIKey(key))
	assert.Len(t, HashCredential(key), 64)

	code, err := GenerateLinkCode()
	require.NoError(t, err)
	assert.Regexp(t, `^DA-[0-9A-F]{8}-[0-9A-F]{8}-[0-9A-F]{8}-[0-9A-F]{8}$`, code)
	assert.NotEqual(t, HashCredential(code), HashCredential(key))

	_, err = ValidateAPIKeyName(" \t ")
	assert.ErrorIs(t, err, ErrInvalidKeyName)
}

func TestInactiveAccountStatusStillSupportsCleanupContracts(t *testing.T) {
	t.Parallel()

	assert.ErrorIs(t, accountStatusError(AccountSuspended), ErrAccountSuspended)
	assert.ErrorIs(t, accountStatusError(AccountBanned), ErrAccountBanned)
	// RevokeAPIKey and UnlinkTelegram use lockAccount rather than this active
	// guard so operator cleanup is still possible after account suspension.
}

func TestStoreSatisfiesRepositoryContract(t *testing.T) {
	t.Parallel()

	var _ QuotaService = (*Store)(nil)
	var _ Repository = (*Store)(nil)
}

func TestOptionsDefaultLinkCodeTTL(t *testing.T) {
	t.Parallel()

	options := normalizedOptions(Options{})
	assert.Equal(t, 10*time.Minute, options.LinkCodeTTL)
	assert.NoError(t, validateOptions(options))
	assert.Error(t, validateOptions(Options{LinkCodeTTL: 0}))
}

func TestStatusErrorsRemainDifferentiated(t *testing.T) {
	t.Parallel()

	assert.NoError(t, accountStatusError(AccountActive))
	assert.True(t, errors.Is(accountStatusError(AccountSuspended), ErrAccountSuspended))
	assert.True(t, errors.Is(accountStatusError(AccountBanned), ErrAccountBanned))
}
