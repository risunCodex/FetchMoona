package http

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fetchmoona/internal/accounts"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const bcryptCost = 12

// webAuthStore is the subset of accounts.Repository needed by the auth
// endpoints. It uses the same HMAC-authenticated web ingress path.
type webAuthStore interface {
	GetUser(ctx context.Context, userID string) (accounts.User, error)
	GetUserByEmail(ctx context.Context, email string) (accounts.User, error)
	GetUserByUsername(ctx context.Context, username string) (accounts.User, error)
	CreateUser(ctx context.Context, email, username, passwordHash string) (accounts.User, error)
	RegistrationAllowed() bool
	AuthenticateOAuth(ctx context.Context, input accounts.OAuthIdentityInput) (accounts.User, error)
	UpdateProfile(ctx context.Context, userID, email, username string, audit accounts.AuditEvent) error
	UpdatePassword(ctx context.Context, userID, newPasswordHash string, audit accounts.AuditEvent) error
}

// webAuthHandler implements the /v1/web/auth/* endpoints.
type webAuthHandler struct {
	store webAuthStore
	log   *slog.Logger
}

func newWebAuthHandler(store webAuthStore, log *slog.Logger) *webAuthHandler {
	return &webAuthHandler{store: store, log: log}
}

// --- Request / Response types ---

type registerRequest struct {
	Email    string `json:"email"`
	Username string `json:"username"`
	Password string `json:"password"`
}

type loginRequest struct {
	Identifier string `json:"identifier"`
	Password   string `json:"password"`
}

type oauthRequest struct {
	Provider     string `json:"provider"`
	Subject      string `json:"subject"`
	Email        string `json:"email"`
	UsernameHint string `json:"usernameHint"`
	LinkExisting bool   `json:"linkExisting"`
}

type oauthReauthRequest struct {
	Provider     string `json:"provider"`
	Subject      string `json:"subject"`
	Email        string `json:"email"`
	UsernameHint string `json:"usernameHint,omitempty"`
}

type profileRequest struct {
	Username string `json:"username,omitempty"`
}

type passwordRequest struct {
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
}

// --- Go-to-Nuxt response payloads (flat, matching Nuxt contracts) ---

type sessionAuthorityResponse struct {
	SessionVersion    int64  `json:"sessionVersion"`
	SecurityChangedAt string `json:"securityChangedAt"`
}

func userSessionAuthority(user accounts.User) sessionAuthorityResponse {
	return sessionAuthorityResponse{
		SessionVersion:    user.SessionVersion,
		SecurityChangedAt: user.SecurityChangedAt.Format(time.RFC3339Nano),
	}
}

// registerResponse matches Nuxt's AuthRegisterResponse.
type registerResponse struct {
	ID string `json:"id"`
	sessionAuthorityResponse
	Role string `json:"role"`
	Plan string `json:"plan"`
}

type authConfigResponse struct {
	RegistrationAllowed bool `json:"registrationAllowed"`
}

// loginResponse matches Nuxt's AuthLoginResponse.
type loginResponse struct {
	UserID string `json:"userId"`
	sessionAuthorityResponse
	Role string `json:"role"`
	Plan string `json:"plan"`
}

// meResponse matches Nuxt's AuthMeResponse.
// Existing profile fields retain their snake_case contract; session authority
// fields use the shared camelCase session contract.
type meResponse struct {
	ID string `json:"id"`
	sessionAuthorityResponse
	Email           string `json:"email"`
	Username        string `json:"username"`
	Role            string `json:"role"`
	Plan            string `json:"plan"`
	Status          string `json:"status"`
	DailyQuotaLimit int    `json:"daily_quota_limit"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

func userToMeResponse(user accounts.User) meResponse {
	return meResponse{
		ID:                       user.ID,
		sessionAuthorityResponse: userSessionAuthority(user),
		Email:                    user.Email,
		Username:                 user.Username,
		Role:                     string(user.Role),
		Plan:                     string(user.Plan),
		Status:                   string(user.Status),
		DailyQuotaLimit:          user.DailyQuotaLimit,
		CreatedAt:                user.CreatedAt.Format(time.RFC3339),
		UpdatedAt:                user.UpdatedAt.Format(time.RFC3339),
	}
}

type userResponse struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	Username  string `json:"username"`
	Role      string `json:"role"`
	Plan      string `json:"plan"`
	Status    string `json:"status"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

func respondRegistrationEmailError(r *http.Request, w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, accounts.ErrDisposableEmail):
		respondErr(r, w, http.StatusBadRequest, "disposable_email_not_allowed", "temporary email is not allowed")
	case errors.Is(err, accounts.ErrPlusEmailAlias):
		respondErr(r, w, http.StatusBadRequest, "plus_email_not_allowed", "plus email aliases are not allowed")
	case errors.Is(err, accounts.ErrTooManyEmailDots):
		respondErr(r, w, http.StatusBadRequest, "email_dots_not_allowed", "email local part may contain at most one dot")
	default:
		respondErr(r, w, http.StatusBadRequest, "email_not_allowed", "email address is not allowed")
	}
}

func userToResponse(u accounts.User) userResponse {
	return userResponse{
		ID:        u.ID,
		Email:     u.Email,
		Username:  u.Username,
		Role:      string(u.Role),
		Plan:      string(u.Plan),
		Status:    string(u.Status),
		CreatedAt: u.CreatedAt.Format(time.RFC3339),
		UpdatedAt: u.UpdatedAt.Format(time.RFC3339),
	}
}

// config exposes public account-creation availability through trusted Nuxt ingress.
func (h *webAuthHandler) config(w http.ResponseWriter, r *http.Request) {
	respondOK(r, w, authConfigResponse{RegistrationAllowed: h.store.RegistrationAllowed()})
}

// --- POST /v1/web/auth/register ---

// Register creates a new user account. It is accessible via Nuxt HMAC
// without X-DA-Account-ID (guest). The first registered user gets admin role.
// POST /v1/web/auth/register
func (h *webAuthHandler) register(w http.ResponseWriter, r *http.Request) {
	if !h.store.RegistrationAllowed() {
		respondErr(r, w, http.StatusForbidden, "registration_disabled", "registration is disabled")
		return
	}
	// Must come via the web channel (HMAC verified); must NOT be authenticated.
	if InternalAccountIDFromContext(r.Context()) != "" {
		respondErr(r, w, http.StatusBadRequest, "already_authenticated", "already authenticated")
		return
	}

	var req registerRequest
	if decoded, err := DecodeJSONBody[registerRequest](w, r); err != nil {
		respondDomainErr(r, w, err)
		return
	} else {
		req = decoded
	}
	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	req.Username = strings.TrimSpace(req.Username)

	if err := accounts.ValidateRegistrationEmail(req.Email); err != nil {
		respondRegistrationEmailError(r, w, err)
		return
	}
	if err := accounts.ValidateUsername(req.Username); err != nil {
		respondErr(r, w, http.StatusBadRequest, "invalid_username", err.Error())
		return
	}
	if err := accounts.ValidatePassword(req.Password); err != nil {
		respondErr(r, w, http.StatusBadRequest, "invalid_password", err.Error())
		return
	}

	// Check if email already exists
	if _, err := h.store.GetUserByEmail(r.Context(), req.Email); err == nil {
		respondErr(r, w, http.StatusConflict, "email_taken", "email already registered")
		return
	}

	passwordHashBytes, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcryptCost)
	if err != nil {
		h.log.Error("password hash error", slog.String("error", err.Error()))
		respondErr(r, w, http.StatusInternalServerError, "service_error", "internal error")
		return
	}

	user, err := h.store.CreateUser(r.Context(), req.Email, req.Username, string(passwordHashBytes))
	if err != nil {
		if errors.Is(err, accounts.ErrRegistrationDisabled) {
			respondErr(r, w, http.StatusForbidden, "registration_disabled", "registration is disabled")
			return
		}
		if errors.Is(err, accounts.ErrEmailNotAllowed) || errors.Is(err, accounts.ErrDisposableEmail) || errors.Is(err, accounts.ErrPlusEmailAlias) || errors.Is(err, accounts.ErrTooManyEmailDots) {
			respondRegistrationEmailError(r, w, err)
			return
		}
		if strings.Contains(err.Error(), "unique") || strings.Contains(err.Error(), "already") {
			respondErr(r, w, http.StatusConflict, "email_taken", "email or username already registered")
			return
		}
		h.log.Error("create user error", slog.String("error", err.Error()))
		respondErr(r, w, http.StatusInternalServerError, "service_error", "failed to create user")
		return
	}

	respondOK(r, w, registerResponse{
		ID:                       user.ID,
		sessionAuthorityResponse: userSessionAuthority(user),
		Role:                     string(user.Role),
		Plan:                     string(user.Plan),
	})
}

// --- POST /v1/web/auth/login ---

// Login authenticates a user by email/username and bcrypt password hash.
// The identifier field may be an email or username.
// It applies a privacy-safe limiter and a dummy-hash timing path so unknown
// identifiers cannot be enumerated by timing or excessive attempts.
// POST /v1/web/auth/login
func (h *webAuthHandler) login(w http.ResponseWriter, r *http.Request) {
	req, err := DecodeJSONBody[loginRequest](w, r)
	if err != nil {
		respondDomainErr(r, w, err)
		return
	}
	req.Identifier = strings.TrimSpace(strings.ToLower(req.Identifier))

	if req.Identifier == "" || req.Password == "" {
		respondDomainErr(r, w, NewDomainError(ErrorCodeInvalidRequest, http.StatusBadRequest, "identifier and password are required", nil, 0))
		return
	}

	// Privacy-safe per-identifier+client rate limit.
	limitKey := authLimitKey(req.Identifier, clientIP(r))
	if !authLoginLimiter.Allow(limitKey) {
		respondDomainErr(r, w, NewDomainError(ErrorCodeRateLimited, http.StatusTooManyRequests, "Too many login attempts. Please wait and try again.", nil, 0))
		return
	}

	// Try resolving as email first, then as username.
	user, err := h.store.GetUserByEmail(r.Context(), req.Identifier)
	if err != nil {
		user, err = h.store.GetUserByUsername(r.Context(), req.Identifier)
		if err != nil {
			// Execute a comparable bcrypt verification against a dummy hash so
			// unknown identifiers cannot be distinguished by timing.
			compareDummyHash(req.Password)
			respondDomainErr(r, w, NewDomainError(ErrorCodeUnauthorized, http.StatusUnauthorized, "invalid email/username or password", nil, 0))
			return
		}
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password)); err != nil {
		respondDomainErr(r, w, NewDomainError(ErrorCodeUnauthorized, http.StatusUnauthorized, "invalid email/username or password", nil, 0))
		return
	}

	// Successful authentication clears the limiter for this key.
	authLoginLimiter.Reset(limitKey)

	if user.Status != accounts.UserActive {
		switch user.Status {
		case accounts.UserSuspended:
			respondErr(r, w, http.StatusForbidden, "account_suspended", "account is suspended")
		case accounts.UserBanned:
			respondErr(r, w, http.StatusForbidden, "account_banned", "account is banned")
		default:
			respondErr(r, w, http.StatusForbidden, "account_unavailable", "account is not available")
		}
		return
	}

	respondOK(r, w, loginResponse{
		UserID:                   user.ID,
		sessionAuthorityResponse: userSessionAuthority(user),
		Role:                     string(user.Role),
		Plan:                     string(user.Plan),
	})
}

// oauth accepts only provider identities already verified by the trusted Nuxt ingress.
func (h *webAuthHandler) oauth(w http.ResponseWriter, r *http.Request) {
	if InternalAccountIDFromContext(r.Context()) != "" {
		respondErr(r, w, http.StatusBadRequest, "already_authenticated", "already authenticated")
		return
	}
	req, err := DecodeJSONBody[oauthRequest](w, r)
	if err != nil {
		respondDomainErr(r, w, err)
		return
	}
	if !authOAuthLimiter.Allow(authLimitKey(req.Provider+":"+req.Subject, clientIP(r))) {
		respondDomainErr(r, w, NewDomainError(ErrorCodeRateLimited, http.StatusTooManyRequests, "Too many attempts. Please wait and try again.", nil, 0))
		return
	}
	user, err := h.store.AuthenticateOAuth(r.Context(), accounts.OAuthIdentityInput{
		Provider: req.Provider, Subject: req.Subject, Email: req.Email, UsernameHint: req.UsernameHint, LinkExisting: req.LinkExisting,
	})
	if err != nil {
		switch {
		case errors.Is(err, accounts.ErrOAuthLinkConsentRequired):
			respondErr(r, w, http.StatusConflict, "oauth_link_consent_required", "this email already uses password login; account sync consent is required")
		case errors.Is(err, accounts.ErrRegistrationDisabled):
			respondErr(r, w, http.StatusForbidden, "registration_disabled", "registration is disabled")
		case errors.Is(err, accounts.ErrEmailNotAllowed), errors.Is(err, accounts.ErrDisposableEmail), errors.Is(err, accounts.ErrPlusEmailAlias), errors.Is(err, accounts.ErrTooManyEmailDots):
			respondRegistrationEmailError(r, w, err)
		case errors.Is(err, accounts.ErrInvalidOAuthIdentity):
			respondErr(r, w, http.StatusBadRequest, "invalid_oauth_identity", "invalid OAuth identity")
		case errors.Is(err, accounts.ErrUserSuspended):
			respondErr(r, w, http.StatusForbidden, "account_suspended", "account is suspended")
		case errors.Is(err, accounts.ErrUserBanned):
			respondErr(r, w, http.StatusForbidden, "account_banned", "account is banned")
		default:
			h.log.Error("OAuth authentication error", slog.String("error", err.Error()))
			respondErr(r, w, http.StatusInternalServerError, "service_error", "failed to authenticate OAuth identity")
		}
		return
	}
	respondOK(r, w, loginResponse{
		UserID:                   user.ID,
		sessionAuthorityResponse: userSessionAuthority(user),
		Role:                     string(user.Role),
		Plan:                     string(user.Plan),
	})
}

// googleReauth verifies a previously linked Google identity for the current
// HMAC-bound account. Unlike oauth, it never provisions or links an account.
func (h *webAuthHandler) googleReauth(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	req, err := DecodeJSONBody[oauthReauthRequest](w, r)
	if err != nil {
		respondDomainErr(r, w, err)
		return
	}
	if !authReauthLimiter.Allow(authLimitKey(req.Provider+":"+req.Subject, clientIP(r))) {
		respondDomainErr(r, w, NewDomainError(ErrorCodeRateLimited, http.StatusTooManyRequests, "Too many attempts. Please wait and try again.", nil, 0))
		return
	}
	store, ok := h.store.(interface {
		VerifyOAuthIdentity(context.Context, string, accounts.OAuthIdentityInput) (accounts.User, error)
	})
	if !ok {
		respondErr(r, w, http.StatusInternalServerError, "service_error", "failed to verify OAuth identity")
		return
	}
	user, err := store.VerifyOAuthIdentity(r.Context(), userID, accounts.OAuthIdentityInput{
		Provider: req.Provider, Subject: req.Subject, Email: req.Email, UsernameHint: req.UsernameHint,
	})
	if err != nil {
		switch {
		case errors.Is(err, accounts.ErrInvalidOAuthIdentity):
			respondErr(r, w, http.StatusForbidden, "recent_auth_failed", "recent authentication failed")
		case errors.Is(err, accounts.ErrUserSuspended):
			respondErr(r, w, http.StatusForbidden, "account_suspended", "account is suspended")
		case errors.Is(err, accounts.ErrUserBanned):
			respondErr(r, w, http.StatusForbidden, "account_banned", "account is banned")
		default:
			h.log.Error("Google reauthentication error", slog.String("error", err.Error()))
			respondErr(r, w, http.StatusInternalServerError, "service_error", "failed to verify OAuth identity")
		}
		return
	}
	respondOK(r, w, loginResponse{
		UserID:                   user.ID,
		sessionAuthorityResponse: userSessionAuthority(user),
		Role:                     string(user.Role),
		Plan:                     string(user.Plan),
	})
}

// --- GET /v1/web/auth/me ---

// me is the current session-authority lookup. It resolves the HMAC-signed
// account ID to the canonical active user instead of trusting session claims.
// GET /v1/web/auth/me
func (h *webAuthHandler) me(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	user, err := h.store.GetUser(r.Context(), userID)
	if err != nil {
		respondErr(r, w, http.StatusUnauthorized, "user_not_found", "user not found")
		return
	}
	if user.Status != accounts.UserActive {
		respondErr(r, w, http.StatusUnauthorized, "account_unavailable", "account is not available")
		return
	}
	respondOK(r, w, userToMeResponse(user))
}

// --- PATCH /v1/web/auth/profile ---

// profile updates the authenticated user's profile with real persistence.
// PATCH /v1/web/auth/profile
func (h *webAuthHandler) profile(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}

	var req struct {
		Email    string `json:"email"`
		Username string `json:"username"`
	}
	if decoded, derr := DecodeJSONBody[struct {
		Email    string `json:"email"`
		Username string `json:"username"`
	}](w, r); derr != nil {
		respondDomainErr(r, w, derr)
		return
	} else {
		req = decoded
	}
	var emailChanged bool
	var usernameChanged bool
	if req.Email != "" {
		req.Email = strings.TrimSpace(strings.ToLower(req.Email))
		if !accounts.ValidateEmail(req.Email) {
			respondErr(r, w, http.StatusBadRequest, "invalid_email", "invalid email address")
			return
		}
		emailChanged = true
	}
	if req.Username != "" {
		req.Username = strings.TrimSpace(req.Username)
		if err := accounts.ValidateUsername(req.Username); err != nil {
			respondErr(r, w, http.StatusBadRequest, "invalid_username", err.Error())
			return
		}
		usernameChanged = true
	}

	if !emailChanged && !usernameChanged {
		respondErr(r, w, http.StatusBadRequest, "invalid_request", "at least one field (email or username) must be provided")
		return
	}

	// Persist the update with audit
	if err := h.store.UpdateProfile(r.Context(), userID, req.Email, req.Username, accounts.AuditEvent{
		ActorUserID:  userID,
		ActorKind:    "user",
		TargetUserID: userID,
		Action:       "user.profile.update",
		Reason:       fmt.Sprintf("profile updated: email=%v username=%v", emailChanged, usernameChanged),
	}); err != nil {
		if strings.Contains(err.Error(), "duplicate") || strings.Contains(err.Error(), "unique") {
			respondErr(r, w, http.StatusConflict, "field_taken", "email or username already in use")
			return
		}
		respondErr(r, w, http.StatusInternalServerError, "service_error", "failed to update profile")
		return
	}

	user, err := h.store.GetUser(r.Context(), userID)
	if err != nil {
		respondErr(r, w, http.StatusUnauthorized, "user_not_found", "user not found")
		return
	}
	if user.Status != accounts.UserActive {
		respondErr(r, w, http.StatusUnauthorized, "account_unavailable", "account is not available")
		return
	}
	respondOK(r, w, userToMeResponse(user))
}

// --- PUT /v1/web/auth/password ---

// password changes the authenticated user's password with real persistence.
// PUT /v1/web/auth/password
func (h *webAuthHandler) password(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}

	var req passwordRequest
	if decoded, derr := DecodeJSONBody[passwordRequest](w, r); derr != nil {
		respondDomainErr(r, w, derr)
		return
	} else {
		req = decoded
	}

	user, err := h.store.GetUser(r.Context(), userID)
	if err != nil {
		respondErr(r, w, http.StatusUnauthorized, "user_not_found", "user not found")
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.CurrentPassword)); err != nil {
		respondErr(r, w, http.StatusUnauthorized, "invalid_password", "current password is incorrect")
		return
	}

	if err := accounts.ValidatePassword(req.NewPassword); err != nil {
		respondErr(r, w, http.StatusBadRequest, "invalid_password", err.Error())
		return
	}

	newHashBytes, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcryptCost)
	if err != nil {
		h.log.Error("password hash error", slog.String("error", err.Error()))
		respondErr(r, w, http.StatusInternalServerError, "service_error", "internal error")
		return
	}

	// Persist the update with audit
	if err := h.store.UpdatePassword(r.Context(), userID, string(newHashBytes), accounts.AuditEvent{
		ActorUserID:  userID,
		ActorKind:    "user",
		TargetUserID: userID,
		Action:       "user.password.update",
		Reason:       "password changed by authenticated user",
	}); err != nil {
		respondErr(r, w, http.StatusInternalServerError, "service_error", "failed to update password")
		return
	}

	respondOK(r, w, map[string]string{"status": "changed"})
}

// --- POST /v1/web/auth/verify-password ---

// verifyPassword checks that the authenticated user's password is correct.
// POST /v1/web/auth/verify-password
func (h *webAuthHandler) verifyPassword(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}

	var req struct {
		Password string `json:"password"`
	}
	if decoded, derr := DecodeJSONBody[struct {
		Password string `json:"password"`
	}](w, r); derr != nil {
		respondDomainErr(r, w, derr)
		return
	} else {
		req = decoded
	}

	user, err := h.store.GetUser(r.Context(), userID)
	if err != nil {
		respondErr(r, w, http.StatusUnauthorized, "user_not_found", "user not found")
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password)); err != nil {
		respondErr(r, w, http.StatusUnauthorized, "invalid_password", "current password is incorrect")
		return
	}

	if user.Status != accounts.UserActive {
		respondErr(r, w, http.StatusForbidden, "account_not_active", "account is not active")
		return
	}

	respondOK(r, w, map[string]any{"valid": true})
}

// --- GET /v1/web/auth/profile ---

// profileGet returns the authenticated user's full profile.
// GET /v1/web/auth/profile
func (h *webAuthHandler) profileGet(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	user, err := h.store.GetUser(r.Context(), userID)
	if err != nil {
		respondErr(r, w, http.StatusUnauthorized, "user_not_found", "user not found")
		return
	}
	if user.Status != accounts.UserActive {
		respondErr(r, w, http.StatusUnauthorized, "account_unavailable", "account is not available")
		return
	}
	respondOK(r, w, userToMeResponse(user))
}

// generateRandomToken generates a cryptographically random hex token.
func generateRandomToken(bytes int) string {
	b := make([]byte, bytes)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(fmt.Sprintf("%d", time.Now().UnixNano())))
	}
	return hex.EncodeToString(b)
}

type webAccountStore interface {
	GetUser(ctx context.Context, userID string) (accounts.User, error)
	GetUserByEmail(ctx context.Context, email string) (accounts.User, error)
	GetUserByUsername(ctx context.Context, username string) (accounts.User, error)
	CreateUser(ctx context.Context, email, username, passwordHash string) (accounts.User, error)
	SetUserStatus(ctx context.Context, userID string, status accounts.UserStatus, audit accounts.AuditEvent) error
	GetDailyUsage(ctx context.Context, userID string) (accounts.DailyUsage, error)
	GetGuestDailyUsage(ctx context.Context, channel accounts.Channel, identityHash string) (accounts.GuestConsumeResult, error)
	UpsertTelegramIdentity(ctx context.Context, input accounts.TelegramIdentityInput) (accounts.TelegramIdentity, error)
	ResolveTelegramIdentity(ctx context.Context, telegramID int64) (accounts.TelegramIdentity, error)
	IssueTelegramLinkCode(ctx context.Context, input accounts.IssueTelegramLinkCodeInput) (accounts.IssuedTelegramLinkCode, error)
	ConsumeTelegramLinkCode(ctx context.Context, input accounts.ConsumeTelegramLinkCodeInput) (accounts.TelegramIdentity, error)
	GetTelegramIdentityForUser(ctx context.Context, userID string) (accounts.TelegramIdentity, error)
	UnlinkTelegram(ctx context.Context, userID string, actor accounts.AuditEvent) error
	ListUsageEvents(ctx context.Context, input accounts.ListUsageEventsInput) (accounts.UsageEventPage, error)
	WriteUsageEvent(ctx context.Context, event accounts.UsageEvent) error
	WriteAuditEvent(ctx context.Context, event accounts.AuditEvent) error
}

type webAccountHandler struct {
	store webAccountStore
	log   *slog.Logger
}

func newWebAccountHandler(store webAccountStore, log *slog.Logger) *webAccountHandler {
	return &webAccountHandler{store: store, log: log}
}

func (h *webAccountHandler) getDailyUsage(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	usage, err := h.store.GetDailyUsage(r.Context(), userID)
	if err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, usage)
}

func (h *webAccountHandler) getDailyUsageRange(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	usage, err := h.store.GetDailyUsage(r.Context(), userID)
	if err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, usage)
}

type accountUsageResponse struct {
	Plan    string               `json:"plan"`
	Daily   accountDailyResponse `json:"daily"`
	ResetAt time.Time            `json:"resetAt"`
}

type accountDailyResponse struct {
	Used         int `json:"used"`
	Limit        int `json:"limit"`
	Remaining    int `json:"remaining"`
	WebUsed      int `json:"webUsed,omitempty"`
	APIUsed      int `json:"apiUsed,omitempty"`
	TelegramUsed int `json:"telegramUsed,omitempty"`
}

func (h *webAccountHandler) usage(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		// Guest web: read-only remaining quota for the hashed client identity.
		ip := clientIP(r)
		result, err := h.store.GetGuestDailyUsage(
			r.Context(),
			accounts.ChannelWeb,
			accounts.HashCredential("web:"+ip),
		)
		if err != nil {
			h.respondAccountError(r, w, err)
			return
		}
		respondOK(r, w, accountUsageResponse{
			Plan: result.Plan,
			Daily: accountDailyResponse{
				Used:      result.Used,
				Limit:     result.Limit,
				Remaining: result.Remaining,
			},
			ResetAt: result.ResetAt,
		})
		return
	}
	usage, err := h.store.GetDailyUsage(r.Context(), userID)
	if err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, accountUsageResponse{
		Plan: string(usage.User.Plan),
		Daily: accountDailyResponse{
			Used:         usage.TotalUsed,
			Limit:        usage.User.DailyQuotaLimit,
			Remaining:    usage.Remaining,
			WebUsed:      usage.WebUsed,
			APIUsed:      usage.APIUsed,
			TelegramUsed: usage.TelegramUsed,
		},
		ResetAt: usage.ResetAt,
	})
}

func (h *webAccountHandler) activity(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}

	input := accounts.ListUsageEventsInput{
		UserID:  userID,
		Page:    1,
		PerPage: 20,
	}
	q := r.URL.Query()
	if v := q.Get("page"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			input.Page = n
		}
	}
	if v := q.Get("perPage"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			input.PerPage = n
		}
	}
	if v := q.Get("channel"); v != "" {
		input.Channel = v
	}
	if v := q.Get("from"); v != "" {
		input.From = v
	}
	if v := q.Get("to"); v != "" {
		input.To = v
	}
	if v := q.Get("operation"); v != "" {
		input.Operation = v
	}
	if v := q.Get("search"); v != "" {
		input.Search = v
	}
	// Body fallback for compatibility with older clients
	if r.Body != nil && r.Body != http.NoBody {
		var bodyInput accounts.ListUsageEventsInput
		if err := json.NewDecoder(r.Body).Decode(&bodyInput); err == nil {
			if input.Page == 1 && bodyInput.Page > 0 {
				input.Page = bodyInput.Page
			}
			if input.PerPage == 20 && bodyInput.PerPage > 0 {
				input.PerPage = bodyInput.PerPage
			}
			if input.Search == "" && bodyInput.Search != "" {
				input.Search = bodyInput.Search
			}
		}
	}
	input.UserID = userID

	page, err := h.store.ListUsageEvents(r.Context(), input)
	if err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, page)
}

func (h *webAccountHandler) telegramStatus(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	identity, err := h.store.GetTelegramIdentityForUser(r.Context(), userID)
	if errors.Is(err, accounts.ErrTelegramUnlinked) {
		respondOK(r, w, map[string]any{"linked": false})
		return
	}
	if err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, map[string]any{
		"linked":     true,
		"telegramId": identity.TelegramID,
		"username":   identity.UsernameSnapshot,
		"linkedAt":   identity.LinkedAt,
	})
}

func (h *webAccountHandler) issueTelegramLinkCode(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	var req struct {
		AuditReason string `json:"reason"`
	}
	if decoded, derr := DecodeJSONBody[struct {
		AuditReason string `json:"reason"`
	}](w, r); derr != nil {
		respondDomainErr(r, w, derr)
		return
	} else {
		req = decoded
	}
	code, err := h.store.IssueTelegramLinkCode(r.Context(), accounts.IssueTelegramLinkCodeInput{
		UserID:      userID,
		ActorUserID: userID,
		AuditReason: req.AuditReason,
	})
	if err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, code)
}

func (h *webAccountHandler) unlinkTelegram(w http.ResponseWriter, r *http.Request) {
	userID := InternalAccountIDFromContext(r.Context())
	if userID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	if err := h.store.UnlinkTelegram(r.Context(), userID, accounts.AuditEvent{
		ActorUserID: userID,
	}); err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, map[string]string{"status": "unlinked"})
}

func (h *webAccountHandler) respondAccountError(r *http.Request, w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, accounts.ErrQuotaExceeded):
		respondErr(r, w, http.StatusTooManyRequests, "quota_exhausted", "daily quota exceeded")
	case errors.Is(err, accounts.ErrUserNotFound), errors.Is(err, accounts.ErrTelegramIdentityNotFound),
		errors.Is(err, accounts.ErrLinkCodeExpired), errors.Is(err, accounts.ErrLinkCodeConsumed),
		errors.Is(err, accounts.ErrInvalidLinkCode), errors.Is(err, accounts.ErrAPIKeyNotFound):
		respondErr(r, w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, accounts.ErrUserSuspended), errors.Is(err, accounts.ErrUserBanned),
		errors.Is(err, accounts.ErrTelegramBanned):
		respondErr(r, w, http.StatusForbidden, "account_unavailable", "account is not available")
	default:
		h.log.Error("account handler error", slog.String("error", err.Error()))
		respondErr(r, w, http.StatusServiceUnavailable, "service_unavailable", "service unavailable")
	}
}

type accountAdminStatusRequest struct {
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	ActorID string `json:"actor_id,omitempty"`
}

func (h *webAccountHandler) adminStatus(w http.ResponseWriter, r *http.Request) {
	operatorUserID := InternalAccountIDFromContext(r.Context())
	if operatorUserID == "" {
		respondErr(r, w, http.StatusUnauthorized, "unauthorized", "unauthorized")
		return
	}
	var req accountAdminStatusRequest
	if decoded, derr := DecodeJSONBody[accountAdminStatusRequest](w, r); derr != nil {
		respondDomainErr(r, w, derr)
		return
	} else {
		req = decoded
	}
	targetID := strings.TrimPrefix(r.URL.Path, "/v1/web/account/status/")
	if targetID == "" {
		respondErr(r, w, http.StatusBadRequest, "invalid_target", "invalid target user ID")
		return
	}
	status := accounts.UserStatus(req.Status)
	if err := h.store.SetUserStatus(r.Context(), targetID, status, accounts.AuditEvent{
		ActorUserID: operatorUserID,
		Reason:      req.Reason,
	}); err != nil {
		h.respondAccountError(r, w, err)
		return
	}
	respondOK(r, w, map[string]string{"status": string(status)})
}

func trustedWebAccountID(r *http.Request) (string, bool) {
	return InternalAccountIDFromContext(r.Context()), true
}
