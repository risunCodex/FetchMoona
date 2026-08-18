package accounts

import (
	"context"
	"testing"
	"time"
)

func TestUserRepositoryRetrievalsIncludeSessionAuthority(t *testing.T) {
	pool := openMigrationTestPool(t)
	ctx := context.Background()
	if err := RunMigrations(ctx, pool); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}

	const userID = "00000000-0000-0000-0000-000000000105"
	securityChangedAt := time.Date(2026, time.March, 4, 5, 6, 7, 0, time.UTC)
	if _, err := pool.Exec(ctx, `
		INSERT INTO users (
			id, email, username, password_hash, role, plan, daily_quota_limit, status,
			session_version, security_changed_at
		) VALUES ($1, 'authority@example.com', 'authority_user', 'sentinel-hash',
			'moderator', 'premium', 1000, 'active', 11, $2)`, userID, securityChangedAt); err != nil {
		t.Fatalf("insert authority user: %v", err)
	}

	store := &Store{pool: pool, options: Options{RegistrationAllowed: true}}
	lookups := []struct {
		name   string
		lookup func() (User, error)
	}{
		{name: "id", lookup: func() (User, error) { return store.GetUser(ctx, userID) }},
		{name: "email", lookup: func() (User, error) { return store.GetUserByEmail(ctx, "AUTHORITY@example.com") }},
		{name: "username", lookup: func() (User, error) { return store.GetUserByUsername(ctx, "authority_user") }},
		{name: "email or username", lookup: func() (User, error) { return store.GetUserByEmailOrUsername(ctx, "authority_user") }},
	}
	for _, lookup := range lookups {
		t.Run(lookup.name, func(t *testing.T) {
			user, err := lookup.lookup()
			if err != nil {
				t.Fatalf("lookup user: %v", err)
			}
			assertUserAuthority(t, user, 11, securityChangedAt)
		})
	}

	usage, err := store.GetDailyUsage(ctx, userID)
	if err != nil {
		t.Fatalf("GetDailyUsage: %v", err)
	}
	assertUserAuthority(t, usage.User, 11, securityChangedAt)

	page, err := store.ListUsers(ctx, ListUsersInput{Page: 1, PerPage: 20})
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	if len(page.Users) != 1 {
		t.Fatalf("ListUsers user count = %d, want 1", len(page.Users))
	}
	assertUserAuthority(t, page.Users[0], 11, securityChangedAt)
	if page.Users[0].PasswordHash != "" {
		t.Fatalf("ListUsers password hash = %q, want redacted", page.Users[0].PasswordHash)
	}

	linked, err := store.AuthenticateOAuth(ctx, OAuthIdentityInput{
		Provider: "google", Subject: "authority-linked", Email: "authority@example.com", LinkExisting: true,
	})
	if err != nil {
		t.Fatalf("AuthenticateOAuth link existing: %v", err)
	}
	assertUserAuthority(t, linked, 11, securityChangedAt)
	linkedAgain, err := store.AuthenticateOAuth(ctx, OAuthIdentityInput{
		Provider: "google", Subject: "authority-linked", Email: "authority@example.com",
	})
	if err != nil {
		t.Fatalf("AuthenticateOAuth resolve linked: %v", err)
	}
	assertUserAuthority(t, linkedAgain, 11, securityChangedAt)

	created, err := store.CreateUser(ctx, "created-authority@example.com", "created_authority", "created-hash")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	assertDefaultUserAuthority(t, created)

	oauthCreated, err := store.AuthenticateOAuth(ctx, OAuthIdentityInput{
		Provider: "google", Subject: "authority-created", Email: "oauth-authority@example.com", UsernameHint: "oauth_authority",
	})
	if err != nil {
		t.Fatalf("AuthenticateOAuth create: %v", err)
	}
	assertDefaultUserAuthority(t, oauthCreated)

	rawKey, err := GenerateAPIKey()
	if err != nil {
		t.Fatalf("GenerateAPIKey: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO user_api_keys (user_id, key_hash, name, scopes)
		VALUES ($1, $2, 'authority key', '["extract"]'::jsonb)`, userID, HashCredential(rawKey)); err != nil {
		t.Fatalf("insert API key: %v", err)
	}
	resolved, err := store.ResolveAPIKey(ctx, rawKey)
	if err != nil {
		t.Fatalf("ResolveAPIKey: %v", err)
	}
	assertUserAuthority(t, resolved.User, 11, securityChangedAt)
	if resolved.User.PasswordHash != "" {
		t.Fatalf("ResolveAPIKey password hash = %q, want omitted", resolved.User.PasswordHash)
	}
}

func assertUserAuthority(t *testing.T, user User, wantVersion int64, wantChangedAt time.Time) {
	t.Helper()
	if user.SessionVersion != wantVersion {
		t.Errorf("session version = %d, want %d", user.SessionVersion, wantVersion)
	}
	if !user.SecurityChangedAt.Equal(wantChangedAt) {
		t.Errorf("security change time = %v, want %v", user.SecurityChangedAt, wantChangedAt)
	}
}

func assertDefaultUserAuthority(t *testing.T, user User) {
	t.Helper()
	if user.SessionVersion != 1 {
		t.Errorf("default session version = %d, want 1", user.SessionVersion)
	}
	if user.SecurityChangedAt.IsZero() {
		t.Error("default security change time is zero")
	}
}
