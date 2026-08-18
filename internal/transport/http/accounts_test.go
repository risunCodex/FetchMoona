package http

import (
	"context"
	"encoding/json"
	"fetchmoona/internal/accounts"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type webAuthStoreMock struct {
	registrationAllowed bool
	getUser             func(context.Context, string) (accounts.User, error)
	getUserByEmail      func(context.Context, string) (accounts.User, error)
	getUserByUsername   func(context.Context, string) (accounts.User, error)
	createUser          func(context.Context, string, string, string) (accounts.User, error)
	authenticateOAuth   func(context.Context, accounts.OAuthIdentityInput) (accounts.User, error)
	verifyOAuthIdentity func(context.Context, string, accounts.OAuthIdentityInput) (accounts.User, error)
	updateProfile       func(context.Context, string, string, string, accounts.AuditEvent) error
	updatePassword      func(context.Context, string, string, accounts.AuditEvent) error
}

func (m *webAuthStoreMock) GetUser(ctx context.Context, userID string) (accounts.User, error) {
	if m.getUser == nil {
		return accounts.User{}, accounts.ErrUserNotFound
	}
	return m.getUser(ctx, userID)
}

func (m *webAuthStoreMock) GetUserByEmail(ctx context.Context, email string) (accounts.User, error) {
	if m.getUserByEmail == nil {
		return accounts.User{}, accounts.ErrUserNotFound
	}
	return m.getUserByEmail(ctx, email)
}

func (m *webAuthStoreMock) GetUserByUsername(ctx context.Context, username string) (accounts.User, error) {
	if m.getUserByUsername == nil {
		return accounts.User{}, accounts.ErrUserNotFound
	}
	return m.getUserByUsername(ctx, username)
}

func (m *webAuthStoreMock) CreateUser(ctx context.Context, email, username, passwordHash string) (accounts.User, error) {
	if m.createUser == nil {
		return accounts.User{}, accounts.ErrUserNotFound
	}
	return m.createUser(ctx, email, username, passwordHash)
}

func (m *webAuthStoreMock) RegistrationAllowed() bool {
	return m.registrationAllowed
}

func (m *webAuthStoreMock) AuthenticateOAuth(ctx context.Context, input accounts.OAuthIdentityInput) (accounts.User, error) {
	if m.authenticateOAuth == nil {
		return accounts.User{}, accounts.ErrInvalidOAuthIdentity
	}
	return m.authenticateOAuth(ctx, input)
}

func (m *webAuthStoreMock) VerifyOAuthIdentity(ctx context.Context, userID string, input accounts.OAuthIdentityInput) (accounts.User, error) {
	if m.verifyOAuthIdentity == nil {
		return accounts.User{}, accounts.ErrInvalidOAuthIdentity
	}
	return m.verifyOAuthIdentity(ctx, userID, input)
}

func (m *webAuthStoreMock) UpdateProfile(ctx context.Context, userID, email, username string, audit accounts.AuditEvent) error {
	if m.updateProfile == nil {
		return nil
	}
	return m.updateProfile(ctx, userID, email, username, audit)
}

func (m *webAuthStoreMock) UpdatePassword(ctx context.Context, userID, passwordHash string, audit accounts.AuditEvent) error {
	if m.updatePassword == nil {
		return nil
	}
	return m.updatePassword(ctx, userID, passwordHash, audit)
}

type authTestEnvelope struct {
	OK    bool           `json:"ok"`
	Data  map[string]any `json:"data"`
	Error string         `json:"error"`
}

func TestWebAuthSuccessResponsesExposeSafeSessionAuthority(t *testing.T) {
	password := "correct-password"
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("hash test password: %v", err)
	}
	user := accounts.User{
		ID:                "018f6f6e-6ccb-7b54-beba-8e66fbb7943c",
		Email:             "user@example.com",
		Username:          "session-user",
		PasswordHash:      string(passwordHash),
		Role:              accounts.UserRoleUser,
		Plan:              accounts.PlanPremium,
		DailyQuotaLimit:   1000,
		Status:            accounts.UserActive,
		SessionVersion:    7,
		SecurityChangedAt: time.Date(2026, time.August, 15, 10, 11, 12, 345000000, time.UTC),
		CreatedAt:         time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC),
		UpdatedAt:         time.Date(2026, time.August, 15, 10, 11, 12, 0, time.UTC),
	}

	tests := []struct {
		name      string
		method    string
		path      string
		body      string
		accountID bool
		idField   string
		profile   bool
		store     func(*testing.T) *webAuthStoreMock
		serve     func(*webAuthHandler, http.ResponseWriter, *http.Request)
	}{
		{
			name:    "registration",
			method:  http.MethodPost,
			path:    "/v1/web/auth/register",
			body:    `{"email":"user@example.com","username":"session-user","password":"correct-password"}`,
			idField: "id",
			store: func(t *testing.T) *webAuthStoreMock {
				t.Helper()
				return &webAuthStoreMock{
					registrationAllowed: true,
					getUserByEmail: func(context.Context, string) (accounts.User, error) {
						return accounts.User{}, accounts.ErrUserNotFound
					},
					createUser: func(_ context.Context, email, username, receivedHash string) (accounts.User, error) {
						if email != user.Email || username != user.Username {
							t.Fatalf("unexpected registration identity: %q %q", email, username)
						}
						if bcrypt.CompareHashAndPassword([]byte(receivedHash), []byte(password)) != nil {
							t.Fatal("registration did not pass a password hash to the store")
						}
						return user, nil
					},
				}
			},
			serve: (*webAuthHandler).register,
		},
		{
			name:    "login",
			method:  http.MethodPost,
			path:    "/v1/web/auth/login",
			body:    `{"identifier":"user@example.com","password":"correct-password"}`,
			idField: "userId",
			store: func(*testing.T) *webAuthStoreMock {
				return &webAuthStoreMock{getUserByEmail: func(context.Context, string) (accounts.User, error) {
					return user, nil
				}}
			},
			serve: (*webAuthHandler).login,
		},
		{
			name:    "oauth",
			method:  http.MethodPost,
			path:    "/v1/web/auth/oauth",
			body:    `{"provider":"google","subject":"provider-subject","email":"user@example.com","usernameHint":"session-user"}`,
			idField: "userId",
			store: func(*testing.T) *webAuthStoreMock {
				return &webAuthStoreMock{authenticateOAuth: func(context.Context, accounts.OAuthIdentityInput) (accounts.User, error) {
					return user, nil
				}}
			},
			serve: (*webAuthHandler).oauth,
		},
		{
			name:      "google reauthentication",
			method:    http.MethodPost,
			path:      "/v1/web/auth/google/reauth",
			body:      `{"provider":"google","subject":"provider-subject","email":"user@example.com"}`,
			accountID: true,
			idField:   "userId",
			store: func(*testing.T) *webAuthStoreMock {
				return &webAuthStoreMock{verifyOAuthIdentity: func(_ context.Context, userID string, input accounts.OAuthIdentityInput) (accounts.User, error) {
					if userID != user.ID || input.Subject != "provider-subject" {
						return accounts.User{}, accounts.ErrInvalidOAuthIdentity
					}
					return user, nil
				}}
			},
			serve: (*webAuthHandler).googleReauth,
		},
		{
			name:      "me",
			method:    http.MethodGet,
			path:      "/v1/web/auth/me",
			accountID: true,
			idField:   "id",
			profile:   true,
			store: func(*testing.T) *webAuthStoreMock {
				return userLookupStore(user)
			},
			serve: (*webAuthHandler).me,
		},
		{
			name:      "profile get",
			method:    http.MethodGet,
			path:      "/v1/web/auth/profile",
			accountID: true,
			idField:   "id",
			profile:   true,
			store: func(*testing.T) *webAuthStoreMock {
				return userLookupStore(user)
			},
			serve: (*webAuthHandler).profileGet,
		},
		{
			name:      "profile update",
			method:    http.MethodPatch,
			path:      "/v1/web/auth/profile",
			body:      `{"username":"session-user"}`,
			accountID: true,
			idField:   "id",
			profile:   true,
			store: func(*testing.T) *webAuthStoreMock {
				store := userLookupStore(user)
				store.updateProfile = func(context.Context, string, string, string, accounts.AuditEvent) error { return nil }
				return store
			},
			serve: (*webAuthHandler).profile,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var bodyReader io.Reader
			if test.body != "" {
				bodyReader = strings.NewReader(test.body)
			}
			req := httptest.NewRequest(test.method, test.path, bodyReader)
			if test.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			if test.accountID {
				req = req.WithContext(context.WithValue(req.Context(), internalAccountIDKey, user.ID))
			}
			rec := httptest.NewRecorder()
			handler := newWebAuthHandler(test.store(t), slog.New(slog.NewTextHandler(io.Discard, nil)))

			test.serve(handler, rec, req)

			assertSafeAuthorityResponse(t, rec, user, test.idField, test.profile)
		})
	}
}

func TestWebAuthMeRejectsMissingOrInactiveUsers(t *testing.T) {
	userID := "018f6f6e-6ccb-7b54-beba-8e66fbb7943c"
	tests := []struct {
		name          string
		withAccountID bool
		lookup        func(context.Context, string) (accounts.User, error)
		errorCode     string
	}{
		{
			name:      "missing signed account identity",
			errorCode: "unauthorized",
		},
		{
			name:          "missing user",
			withAccountID: true,
			lookup: func(context.Context, string) (accounts.User, error) {
				return accounts.User{}, accounts.ErrUserNotFound
			},
			errorCode: "user_not_found",
		},
		{
			name:          "inactive user",
			withAccountID: true,
			lookup: func(context.Context, string) (accounts.User, error) {
				return accounts.User{ID: userID, Status: accounts.UserSuspended}, nil
			},
			errorCode: "account_unavailable",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := &webAuthStoreMock{getUser: test.lookup}
			handler := newWebAuthHandler(store, slog.New(slog.NewTextHandler(io.Discard, nil)))
			req := httptest.NewRequest(http.MethodGet, "/v1/web/auth/me", nil)
			if test.withAccountID {
				req = req.WithContext(context.WithValue(req.Context(), internalAccountIDKey, userID))
			}
			rec := httptest.NewRecorder()

			handler.me(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
			}
			var envelope authTestEnvelope
			if err := json.NewDecoder(rec.Body).Decode(&envelope); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if envelope.OK {
				t.Fatal("inactive or missing user unexpectedly received a successful authority response")
			}
			if envelope.Error != test.errorCode {
				t.Fatalf("error = %q, want %q", envelope.Error, test.errorCode)
			}
		})
	}
}

func userLookupStore(user accounts.User) *webAuthStoreMock {
	return &webAuthStoreMock{getUser: func(_ context.Context, userID string) (accounts.User, error) {
		if userID != user.ID {
			return accounts.User{}, accounts.ErrUserNotFound
		}
		return user, nil
	}}
}

func assertSafeAuthorityResponse(t *testing.T, rec *httptest.ResponseRecorder, user accounts.User, idField string, profile bool) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body = %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var envelope authTestEnvelope
	if err := json.NewDecoder(rec.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !envelope.OK {
		t.Fatalf("response was not successful: %#v", envelope)
	}
	if got := envelope.Data[idField]; got != user.ID {
		t.Fatalf("%s = %#v, want %q", idField, got, user.ID)
	}
	if got := envelope.Data["role"]; got != string(user.Role) {
		t.Fatalf("role = %#v, want %q", got, user.Role)
	}
	if got := envelope.Data["plan"]; got != string(user.Plan) {
		t.Fatalf("plan = %#v, want %q", got, user.Plan)
	}
	if got := envelope.Data["sessionVersion"]; got != float64(user.SessionVersion) {
		t.Fatalf("sessionVersion = %#v, want %d", got, user.SessionVersion)
	}
	wantSecurityChangedAt := user.SecurityChangedAt.Format(time.RFC3339Nano)
	if got := envelope.Data["securityChangedAt"]; got != wantSecurityChangedAt {
		t.Fatalf("securityChangedAt = %#v, want %q", got, wantSecurityChangedAt)
	}
	for _, forbidden := range []string{"password", "passwordHash", "password_hash"} {
		if _, exists := envelope.Data[forbidden]; exists {
			t.Fatalf("response exposed forbidden field %q", forbidden)
		}
	}
	if strings.Contains(rec.Body.String(), user.PasswordHash) {
		t.Fatal("response exposed the stored password hash")
	}
	if profile {
		for field, want := range map[string]any{
			"email":             user.Email,
			"username":          user.Username,
			"status":            string(user.Status),
			"daily_quota_limit": float64(user.DailyQuotaLimit),
			"created_at":        user.CreatedAt.Format(time.RFC3339),
			"updated_at":        user.UpdatedAt.Format(time.RFC3339),
		} {
			if got := envelope.Data[field]; got != want {
				t.Fatalf("%s = %#v, want %#v", field, got, want)
			}
		}
	}
}
