package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"fetchmoona/internal/accounts"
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
	SetUserStatus(ctx context.Context, userID string, status accounts.UserStatus, audit accounts.AuditEvent) error
	CountUsers(ctx context.Context) (int, error)
	UpdateProfile(ctx context.Context, userID, email, username string, audit accounts.AuditEvent) error
	UpdatePassword(ctx context.Context, userID, newPasswordHash string, audit accounts.AuditEvent) error
	GetUserByEmailOrUsername(ctx context.Context, identifier string) (accounts.User, error)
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

type profileRequest struct {
	Username string `json:"username,omitempty"`
}

type passwordRequest struct {
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
}

// --- Go-to-Nuxt response payloads (flat, matching Nuxt contracts) ---

// registerResponse matches Nuxt's AuthRegisterResponse.
type registerResponse struct {
	ID   string `json:"id"`
	Role string `json:"role"`
	Plan string `json:"plan"`
}

// loginResponse matches Nuxt's AuthLoginResponse.
type loginResponse struct {
	UserID string `json:"userId"`
	Role   string `json:"role"`
	Plan   string `json:"plan"`
}

// meResponse matches Nuxt's AuthMeResponse.
// JSON tags are deliberately snake_case to match the Nuxt contract.
type meResponse struct {
	ID              string `json:"id"`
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
		ID:              user.ID,
		Email:           user.Email,
		Username:        user.Username,
		Role:            string(user.Role),
		Plan:            string(user.Plan),
		Status:          string(user.Status),
		DailyQuotaLimit: user.DailyQuotaLimit,
		CreatedAt:       user.CreatedAt.Format(time.RFC3339),
		UpdatedAt:       user.UpdatedAt.Format(time.RFC3339),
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

// --- POST /v1/web/auth/register ---

// Register creates a new user account. It is accessible via Nuxt HMAC
// without X-DA-Account-ID (guest). The first registered user gets admin role.
// POST /v1/web/auth/register
func (h *webAuthHandler) register(w http.ResponseWriter, r *http.Request) {
	// Must come via the web channel (HMAC verified); must NOT be authenticated.
	if InternalAccountIDFromContext(r.Context()) != "" {
		respondErr(r, w, http.StatusBadRequest, "already_authenticated", "already authenticated")
		return
	}

	var req registerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(r, w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	req.Email = strings.TrimSpace(strings.ToLower(req.Email))
	req.Username = strings.TrimSpace(req.Username)

	if !accounts.ValidateEmail(req.Email) {
		respondErr(r, w, http.StatusBadRequest, "invalid_email", "invalid email address")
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
		if strings.Contains(err.Error(), "unique") || strings.Contains(err.Error(), "already") {
			respondErr(r, w, http.StatusConflict, "email_taken", "email or username already registered")
			return
		}
		h.log.Error("create user error", slog.String("error", err.Error()))
		respondErr(r, w, http.StatusInternalServerError, "service_error", "failed to create user")
		return
	}

	respondOK(r, w, registerResponse{
		ID:   user.ID,
		Role: string(user.Role),
		Plan: string(user.Plan),
	})
}

// --- POST /v1/web/auth/login ---

// Login authenticates a user by email/username and bcrypt password hash.
// The identifier field may be an email or username.
// POST /v1/web/auth/login
func (h *webAuthHandler) login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(r, w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}
	req.Identifier = strings.TrimSpace(strings.ToLower(req.Identifier))

	if req.Identifier == "" || req.Password == "" {
		respondErr(r, w, http.StatusBadRequest, "invalid_request", "identifier and password are required")
		return
	}

	// Try resolving as email first, then as username
	user, err := h.store.GetUserByEmail(r.Context(), req.Identifier)
	if err != nil {
		// Not found by email — try username
		user, err = h.store.GetUserByUsername(r.Context(), req.Identifier)
		if err != nil {
			// Don't reveal whether the identifier exists
			respondErr(r, w, http.StatusUnauthorized, "invalid_credentials", "invalid email/username or password")
			return
		}
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(req.Password)); err != nil {
		respondErr(r, w, http.StatusUnauthorized, "invalid_credentials", "invalid email/username or password")
		return
	}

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
		UserID: user.ID,
		Role:   string(user.Role),
		Plan:   string(user.Plan),
	})
}

// --- GET /v1/web/auth/me ---

// me returns the authenticated user's profile from the HMAC-authenticated
// X-DA-Account-ID context.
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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(r, w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(r, w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondErr(r, w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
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
	respondOK(r, w, meResponse{
		ID:              user.ID,
		Email:           user.Email,
		Username:        user.Username,
		Role:            string(user.Role),
		Plan:            string(user.Plan),
		Status:          string(user.Status),
		CreatedAt:       user.CreatedAt.Format(time.RFC3339),
		DailyQuotaLimit: user.DailyQuotaLimit,
	})
}

// generateRandomToken generates a cryptographically random hex token.
func generateRandomToken(bytes int) string {
	b := make([]byte, bytes)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(fmt.Sprintf("%d", time.Now().UnixNano())))
	}
	return hex.EncodeToString(b)
}
