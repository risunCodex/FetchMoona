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
	cost, ok := operationCosts[operation]
	if !ok {
		return 0, ErrInvalidOperation
	}
	return cost, nil
}

func ValidateGuestConsumeInput(input GuestConsumeInput) (GuestConsumeInput, error) {
	if input.Channel != ChannelWeb && input.Channel != ChannelAPI && input.Channel != ChannelTelegram {
		return input, ErrInvalidChannel
	}
	if input.IdentityHash == "" {
		return input, fmt.Errorf("accounts: guest identity hash is required")
	}
	cost, err := CostForOperation(input.Operation)
	if err != nil {
		return input, err
	}
	input.Cost = cost
	return input, nil
}

func ValidateConsumeInput(input ConsumeInput) (ConsumeInput, error) {
	if !validUUID(input.UserID) {
		return input, ErrInvalidUserID
	}
	if input.Channel != ChannelWeb && input.Channel != ChannelAPI && input.Channel != ChannelTelegram {
		return input, ErrInvalidChannel
	}
	input.Operation = strings.ToLower(strings.TrimSpace(input.Operation))
	cost, err := CostForOperation(input.Operation)
	if err != nil {
		return input, err
	}
	if input.Cost != 0 && input.Cost != cost {
		return input, ErrInvalidCost
	}
	input.Cost = cost
	return input, nil
}

func ValidateAPIKeyName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 120 {
		return "", ErrInvalidKeyName
	}
	return name, nil
}

func HashCredential(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}

func GenerateAPIKey() (string, error) {
	return randomHex(32)
}

func GenerateLinkCode() (string, error) {
	code, err := randomHex(16)
	if err != nil {
		return "", err
	}
	return "DA-" + strings.ToUpper(code[:8]) + "-" + strings.ToUpper(code[8:16]) + "-" + strings.ToUpper(code[16:24]) + "-" + strings.ToUpper(code[24:32]), nil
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
	if _, err := hex.DecodeString(value); err != nil {
		return false
	}
	return true
}

func randomHex(bytes int) (string, error) {
	b := make([]byte, bytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("accounts: random hex generation: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func normalizedOptions(options Options) Options {
	if options.LinkCodeTTL <= 0 {
		options.LinkCodeTTL = 10 * time.Minute
	}
	return options
}

func validateOptions(options Options) error {
	if options.LinkCodeTTL <= 0 {
		return fmt.Errorf("accounts: link code TTL must be positive")
	}
	return nil
}

// ValidateEmail performs basic email format validation.
func ValidateEmail(email string) bool {
	if email == "" || len(email) > 254 {
		return false
	}
	at := strings.LastIndex(email, "@")
	if at < 1 || at >= len(email)-1 {
		return false
	}
	local := email[:at]
	domain := email[at+1:]
	if len(local) == 0 || len(domain) < 3 {
		return false
	}
	dot := strings.LastIndex(domain, ".")
	return dot > 0 && dot < len(domain)-1
}

// ValidatePassword returns nil if the password meets minimum requirements.
func ValidatePassword(password string) error {
	if len(password) < 8 {
		return fmt.Errorf("accounts: password must be at least 8 characters")
	}
	if len(password) > 128 {
		return fmt.Errorf("accounts: password must be at most 128 characters")
	}
	return nil
}

// ValidateUsername returns nil if the username is valid.
func ValidateUsername(username string) error {
	if len(username) < 3 || len(username) > 32 {
		return fmt.Errorf("accounts: username must be between 3 and 32 characters")
	}
	return nil
}
