package accounts

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

var operationCosts = map[string]int{
	"extract":  1,
	"download": 1,
	"merge":    0,
	"convert":  12,
}

func CostForOperation(operation string) (int, error) {
	cost, ok := operationCosts[strings.ToLower(strings.TrimSpace(operation))]
	if !ok {
		return 0, fmt.Errorf("%w: %q", ErrInvalidOperation, operation)
	}
	return cost, nil
}

func ValidateGuestConsumeInput(input GuestConsumeInput) (GuestConsumeInput, error) {
	if input.Channel != ChannelWeb && input.Channel != ChannelAPI && input.Channel != ChannelTelegram {
		return GuestConsumeInput{}, fmt.Errorf("%w: %q", ErrInvalidChannel, input.Channel)
	}
	if len(input.IdentityHash) != 64 {
		return GuestConsumeInput{}, fmt.Errorf("accounts: invalid guest identity hash")
	}
	if _, err := hex.DecodeString(input.IdentityHash); err != nil {
		return GuestConsumeInput{}, fmt.Errorf("accounts: invalid guest identity hash")
	}
	cost, err := CostForOperation(input.Operation)
	if err != nil {
		return GuestConsumeInput{}, err
	}
	if input.Cost != 0 && input.Cost != cost {
		return GuestConsumeInput{}, fmt.Errorf("%w: %s must cost %d", ErrInvalidCost, input.Operation, cost)
	}
	input.Operation = strings.ToLower(strings.TrimSpace(input.Operation))
	input.Cost = cost
	return input, nil
}

func ValidateConsumeInput(input ConsumeInput) (ConsumeInput, error) {
	if !validUUID(input.AccountID) {
		return ConsumeInput{}, ErrInvalidAccountID
	}
	if input.Channel != ChannelWeb && input.Channel != ChannelAPI && input.Channel != ChannelTelegram {
		return ConsumeInput{}, fmt.Errorf("%w: %q", ErrInvalidChannel, input.Channel)
	}
	cost, err := CostForOperation(input.Operation)
	if err != nil {
		return ConsumeInput{}, err
	}
	if input.Cost != 0 && input.Cost != cost {
		return ConsumeInput{}, fmt.Errorf("%w: %s must cost %d", ErrInvalidCost, input.Operation, cost)
	}
	input.Operation = strings.ToLower(strings.TrimSpace(input.Operation))
	input.Cost = cost
	input.RequestID = strings.TrimSpace(input.RequestID)
	if len(input.RequestID) > 128 {
		return ConsumeInput{}, fmt.Errorf("%w: request ID is too long", ErrTelemetryRequiredField)
	}
	return input, nil
}

func ValidateAPIKeyName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || len(name) > 120 {
		return "", ErrInvalidKeyName
	}
	return name, nil
}

func HashCredential(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func GenerateAPIKey() (string, error) {
	return randomHex(32)
}

func GenerateLinkCode() (string, error) {
	raw, err := randomHex(16)
	if err != nil {
		return "", err
	}
	return "DA-" + strings.ToUpper(raw[:8]) + "-" + strings.ToUpper(raw[8:16]) + "-" + strings.ToUpper(raw[16:24]) + "-" + strings.ToUpper(raw[24:]), nil
}

func normalizeLinkCode(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

func validUUID(value string) bool {
	_, err := uuid.Parse(value)
	return err == nil
}

func validRawAPIKey(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func randomHex(bytes int) (string, error) {
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("accounts: generate credential: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func normalizedOptions(options Options) Options {
	if options.LinkCodeTTL <= 0 {
		options.LinkCodeTTL = 10 * time.Minute
	}
	return options
}

func validateOptions(options Options) error {
	if options.LinkCodeTTL <= 0 {
		return fmt.Errorf("accounts: invalid link code TTL")
	}
	return nil
}
