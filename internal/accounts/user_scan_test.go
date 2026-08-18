package accounts

import (
	"fmt"
	"testing"
	"time"
)

type scannerFunc func(...any) error

func (scan scannerFunc) Scan(destinations ...any) error {
	return scan(destinations...)
}

func TestScanUserIncludesSessionAuthority(t *testing.T) {
	createdAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	updatedAt := createdAt.Add(2 * time.Hour)
	securityChangedAt := createdAt.Add(time.Hour)

	row := scannerFunc(func(destinations ...any) error {
		if len(destinations) != 12 {
			return fmt.Errorf("destination count = %d, want 12", len(destinations))
		}
		*destinations[0].(*string) = "00000000-0000-0000-0000-000000000103"
		*destinations[1].(*string) = "scan@example.com"
		*destinations[2].(*string) = "scan_user"
		*destinations[3].(*string) = "sentinel-hash"
		*destinations[4].(*string) = string(UserRoleModerator)
		*destinations[5].(*string) = string(PlanPremium)
		*destinations[6].(*int) = 1000
		*destinations[7].(*string) = string(UserActive)
		*destinations[8].(*int64) = 7
		*destinations[9].(*time.Time) = securityChangedAt
		*destinations[10].(*time.Time) = createdAt
		*destinations[11].(*time.Time) = updatedAt
		return nil
	})

	got, err := scanUser(row)
	if err != nil {
		t.Fatalf("scanUser: %v", err)
	}
	want := User{
		ID:                "00000000-0000-0000-0000-000000000103",
		Email:             "scan@example.com",
		Username:          "scan_user",
		PasswordHash:      "sentinel-hash",
		Role:              UserRoleModerator,
		Plan:              PlanPremium,
		DailyQuotaLimit:   1000,
		Status:            UserActive,
		SessionVersion:    7,
		SecurityChangedAt: securityChangedAt,
		CreatedAt:         createdAt,
		UpdatedAt:         updatedAt,
	}
	if got != want {
		t.Fatalf("scanUser result = %+v, want %+v", got, want)
	}
}

func TestScanResolvedAPIKeyIncludesSessionAuthority(t *testing.T) {
	createdAt := time.Date(2026, time.February, 3, 4, 5, 6, 0, time.UTC)
	securityChangedAt := createdAt.Add(time.Minute)
	lastUsedAt := createdAt.Add(2 * time.Minute)

	row := scannerFunc(func(destinations ...any) error {
		if len(destinations) != 19 {
			return fmt.Errorf("destination count = %d, want 19", len(destinations))
		}
		*destinations[0].(*string) = "key-id"
		*destinations[1].(*string) = "00000000-0000-0000-0000-000000000104"
		*destinations[2].(*string) = "integration"
		*destinations[3].(*[]byte) = []byte(`["extract"]`)
		*destinations[4].(*[]byte) = []byte(`{"rpm":60}`)
		*destinations[5].(*time.Time) = createdAt
		*destinations[6].(**time.Time) = &lastUsedAt
		*destinations[7].(**time.Time) = nil
		*destinations[8].(*string) = "00000000-0000-0000-0000-000000000104"
		*destinations[9].(*string) = "resolved@example.com"
		*destinations[10].(*string) = "resolved_user"
		*destinations[11].(*UserRole) = UserRoleAdmin
		*destinations[12].(*Plan) = PlanMax
		*destinations[13].(*int) = 5000
		*destinations[14].(*UserStatus) = UserActive
		*destinations[15].(*int64) = 9
		*destinations[16].(*time.Time) = securityChangedAt
		*destinations[17].(*time.Time) = createdAt
		*destinations[18].(*time.Time) = createdAt
		return nil
	})

	got, err := scanResolvedAPIKey(row)
	if err != nil {
		t.Fatalf("scanResolvedAPIKey: %v", err)
	}
	if got.User.SessionVersion != 9 {
		t.Errorf("resolved user session version = %d, want 9", got.User.SessionVersion)
	}
	if got.User.SecurityChangedAt != securityChangedAt {
		t.Errorf("resolved user security change time = %v, want %v", got.User.SecurityChangedAt, securityChangedAt)
	}
	if got.User.PasswordHash != "" {
		t.Errorf("resolved API key user password hash = %q, want empty", got.User.PasswordHash)
	}
	if len(got.Scopes) != 1 || got.Scopes[0] != "extract" {
		t.Errorf("resolved key scopes = %v, want [extract]", got.Scopes)
	}
}
