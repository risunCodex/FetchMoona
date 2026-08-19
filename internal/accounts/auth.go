package accounts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"regexp"
	"strings"
	"time"
)

var operationCosts = map[string]int{
	"extract": 1,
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

// APIKeyLimit returns how many active API keys a plan may hold.
// Free users cannot create keys; only premium and max can.
func APIKeyLimit(plan Plan) int {
	switch plan {
	case PlanPremium:
		return 2
	case PlanMax:
		return 5
	default:
		return 0
	}
}

func ValidateAPIKeyName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 120 {
		return "", ErrInvalidKeyName
	}
	return name, nil
}

func GenerateAPIKey() (string, error) {
	return randomHex(32)
}

func validRawAPIKey(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func HashCredential(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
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

var oauthUsernameChars = regexp.MustCompile(`[^a-z0-9_-]+`)

func oauthUsername(hint, email, subject string) string {
	base := strings.ToLower(strings.TrimSpace(hint))
	if base == "" {
		base = strings.SplitN(email, "@", 2)[0]
	}
	base = strings.Trim(oauthUsernameChars.ReplaceAllString(base, "-"), "-_")
	if len(base) < 3 {
		base = "user"
	}
	if len(base) > 23 {
		base = base[:23]
	}
	suffix := HashCredential(subject)[:8]
	return base + "-" + suffix
}

// AuthenticateOAuth atomically resolves, links, or creates a verified OAuth identity.
func (s *Store) AuthenticateOAuth(ctx context.Context, input OAuthIdentityInput) (User, error) {
	input.Provider = strings.ToLower(strings.TrimSpace(input.Provider))
	input.Subject = strings.TrimSpace(input.Subject)
	input.Email = strings.ToLower(strings.TrimSpace(input.Email))
	if input.Provider != "google" || input.Subject == "" || len(input.Subject) > 255 || !ValidateEmail(input.Email) {
		return User{}, ErrInvalidOAuthIdentity
	}

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return User{}, fmt.Errorf("accounts: begin OAuth authentication: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "oauth:"+input.Provider+":"+input.Subject); err != nil {
		return User{}, fmt.Errorf("accounts: lock OAuth identity: %w", err)
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "oauth-email:"+input.Email); err != nil {
		return User{}, fmt.Errorf("accounts: lock OAuth email: %w", err)
	}

	linkedIdentity := true
	user, err := scanUser(tx.QueryRow(ctx, `
		SELECT u.id, u.email, u.username, u.password_hash, u.role, u.plan, u.daily_quota_limit,
		       u.status, u.session_version, u.security_changed_at, u.created_at, u.updated_at
		FROM user_oauth_identities identity
		JOIN users u ON u.id = identity.user_id
		WHERE identity.provider = $1 AND identity.subject = $2`, input.Provider, input.Subject))
	if err == pgx.ErrNoRows {
		linkedIdentity = false
		user, err = scanUser(tx.QueryRow(ctx, `
			SELECT id, email, username, password_hash, role, plan, daily_quota_limit,
			       status, session_version, security_changed_at, created_at, updated_at
			FROM users WHERE LOWER(email) = LOWER($1)`, input.Email))
		if err == nil && !input.LinkExisting {
			return User{}, ErrOAuthLinkConsentRequired
		}
	}
	if err == pgx.ErrNoRows {
		if !s.options.RegistrationAllowed {
			return User{}, ErrRegistrationDisabled
		}
		if err := ValidateRegistrationEmail(input.Email); err != nil {
			return User{}, err
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "accounts:first-user"); err != nil {
			return User{}, fmt.Errorf("accounts: lock OAuth provisioning: %w", err)
		}
		var count int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&count); err != nil {
			return User{}, fmt.Errorf("accounts: count OAuth users: %w", err)
		}
		role := UserRoleUser
		if count == 0 {
			role = UserRoleAdmin
		}
		plan := PlanFree
		username := oauthUsername(input.UsernameHint, input.Email, input.Subject)
		passwordHash := "oauth:" + input.Provider + ":" + HashCredential(input.Subject)
		user, err = scanUser(tx.QueryRow(ctx, `
			INSERT INTO users (email, username, password_hash, role, plan, daily_quota_limit)
			VALUES ($1, $2, $3, $4, $5, $6)
			RETURNING id, email, username, password_hash, role, plan, daily_quota_limit,
				          status, session_version, security_changed_at, created_at, updated_at`, input.Email, username, passwordHash, role, plan, DefaultQuota(plan)))
	}
	if err != nil {
		return User{}, fmt.Errorf("accounts: resolve OAuth user: %w", err)
	}
	if user.Status != UserActive {
		return User{}, userStatusError(user.Status)
	}
	if !linkedIdentity || input.LinkExisting {
		if _, err := tx.Exec(ctx, `
		INSERT INTO user_oauth_identities (provider, subject, user_id, email_snapshot)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (provider, subject) DO UPDATE
		SET email_snapshot = EXCLUDED.email_snapshot, updated_at = now()`, input.Provider, input.Subject, user.ID, input.Email); err != nil {
			return User{}, fmt.Errorf("accounts: link OAuth identity: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return User{}, fmt.Errorf("accounts: commit OAuth authentication: %w", err)
	}
	return user, nil
}

// VerifyOAuthIdentity confirms that a provider identity is already linked to
// the authenticated account. It never creates or links identities.
func (s *Store) VerifyOAuthIdentity(ctx context.Context, userID string, input OAuthIdentityInput) (User, error) {
	input.Provider = strings.ToLower(strings.TrimSpace(input.Provider))
	input.Subject = strings.TrimSpace(input.Subject)
	input.Email = strings.ToLower(strings.TrimSpace(input.Email))
	if userID == "" || input.Provider != "google" || input.Subject == "" || len(input.Subject) > 255 || !ValidateEmail(input.Email) {
		return User{}, ErrInvalidOAuthIdentity
	}
	user, err := scanUser(s.pool.QueryRow(ctx, `
		SELECT u.id, u.email, u.username, u.password_hash, u.role, u.plan, u.daily_quota_limit,
		       u.status, u.session_version, u.security_changed_at, u.created_at, u.updated_at
		FROM user_oauth_identities identity
		JOIN users u ON u.id = identity.user_id
		WHERE identity.provider = $1 AND identity.subject = $2 AND identity.user_id = $3`, input.Provider, input.Subject, userID))
	if err == pgx.ErrNoRows {
		return User{}, ErrInvalidOAuthIdentity
	}
	if err != nil {
		return User{}, fmt.Errorf("accounts: verify OAuth identity: %w", err)
	}
	if user.Status != UserActive {
		return User{}, userStatusError(user.Status)
	}
	return user, nil
}

// ListUsersInput defines the bounded operator user query.
type ListUsersInput struct {
	PerPage int
	Cursor  string
	Search  string
	Plan    Plan
	Status  UserStatus
}

// UserPage is a paginated operator user projection.
type UserPage struct {
	Users      []User `json:"users"`
	PerPage    int    `json:"perPage"`
	HasMore    bool   `json:"hasMore"`
	NextCursor string `json:"nextCursor,omitempty"`
}

// AuditEventRecord is the safe operator-visible audit projection.
type AuditEventRecord struct {
	ID         string    `json:"id"`
	OccurredAt time.Time `json:"occurredAt"`
	ActorKind  string    `json:"actorKind"`
	Action     string    `json:"action"`
	Reason     string    `json:"reason,omitempty"`
}

// ListUsers returns a bounded, filtered user page for trusted operators.
func (s *Store) ListUsers(ctx context.Context, input ListUsersInput) (UserPage, error) {
	perPage := input.PerPage
	if perPage < 1 {
		perPage = 20
	}
	if perPage > 100 {
		perPage = 100
	}

	conditions := make([]string, 0, 3)
	args := make([]any, 0, 5)
	if search := strings.TrimSpace(input.Search); search != "" {
		args = append(args, "%"+search+"%")
		conditions = append(conditions, fmt.Sprintf("(email ILIKE $%d OR username ILIKE $%d)", len(args), len(args)))
	}
	if input.Plan != "" {
		if input.Plan != PlanFree && input.Plan != PlanPremium && input.Plan != PlanMax {
			return UserPage{}, ErrInvalidPlan
		}
		args = append(args, input.Plan)
		conditions = append(conditions, fmt.Sprintf("plan = $%d", len(args)))
	}
	if input.Status != "" {
		switch input.Status {
		case UserActive, UserSuspended, UserBanned:
		default:
			return UserPage{}, ErrInvalidUserStatus
		}
		args = append(args, input.Status)
		conditions = append(conditions, fmt.Sprintf("status = $%d", len(args)))
	}
	scope := cursorScope("users", strings.TrimSpace(input.Search), string(input.Plan), string(input.Status))
	cursor, err := s.decodeCursor(input.Cursor, scope)
	if err != nil {
		return UserPage{}, err
	}
	if !cursor.Time.IsZero() {
		args = append(args, cursor.Time, cursor.ID)
		timeArg := len(args) - 1
		idArg := len(args)
		conditions = append(conditions, fmt.Sprintf("(created_at, id) < ($%d, $%d)", timeArg, idArg))
	}
	where := ""
	if len(conditions) > 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}

	args = append(args, perPage+1)
	rows, err := s.pool.Query(ctx, `SELECT id, email, username, password_hash, role, plan, daily_quota_limit, status,
		session_version, security_changed_at, created_at, updated_at FROM users`+where+fmt.Sprintf(" ORDER BY created_at DESC, id DESC LIMIT $%d", len(args)), args...)
	if err != nil {
		return UserPage{}, fmt.Errorf("accounts: list operator users: %w", err)
	}
	defer rows.Close()
	users := make([]User, 0, perPage+1)
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return UserPage{}, fmt.Errorf("accounts: scan operator user: %w", err)
		}
		user.PasswordHash = ""
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		return UserPage{}, fmt.Errorf("accounts: iterate operator users: %w", err)
	}
	hasMore := len(users) > perPage
	if hasMore {
		users = users[:perPage]
	}
	nextCursor := ""
	if hasMore {
		last := users[len(users)-1]
		nextCursor, err = s.encodeCursor(scope, last.CreatedAt, last.ID)
		if err != nil {
			return UserPage{}, fmt.Errorf("accounts: encode user cursor: %w", err)
		}
	}
	return UserPage{Users: users, PerPage: perPage, HasMore: hasMore, NextCursor: nextCursor}, nil
}

// SetUserPlan atomically changes a user's entitlement and default quota.
func (s *Store) SetUserPlan(ctx context.Context, userID string, plan Plan, audit AuditEvent) error {
	if !validUUID(userID) {
		return ErrInvalidUserID
	}
	if plan != PlanFree && plan != PlanPremium && plan != PlanMax {
		return ErrInvalidPlan
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("accounts: begin plan change: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var current Plan
	if err := tx.QueryRow(ctx, `SELECT plan FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&current); err == pgx.ErrNoRows {
		return ErrUserNotFound
	} else if err != nil {
		return fmt.Errorf("accounts: lock user plan: %w", err)
	}
	if current == plan {
		return ErrUserPlanUnchanged
	}
	if _, err := tx.Exec(ctx, `
		UPDATE users
		SET plan = $2,
			daily_quota_limit = $3,
			session_version = session_version + 1,
			security_changed_at = now()
		WHERE id = $1`, userID, plan, DefaultQuota(plan)); err != nil {
		return fmt.Errorf("accounts: update user plan: %w", err)
	}
	audit.Action = "user.plan.set"
	audit.TargetUserID = userID
	if err := writeAuditEvent(ctx, tx, audit); err != nil {
		return fmt.Errorf("accounts: audit user plan: %w", err)
	}
	return tx.Commit(ctx)
}

// ListAuditEvents returns recent safe audit records for one user.
func (s *Store) ListAuditEvents(ctx context.Context, userID string, limit int) ([]AuditEventRecord, error) {
	if !validUUID(userID) {
		return nil, ErrInvalidUserID
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `SELECT id, occurred_at, actor_kind, action, COALESCE(reason, '')
		FROM audit_events WHERE target_user_id = $1 ORDER BY occurred_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("accounts: list audit events: %w", err)
	}
	defer rows.Close()
	records := make([]AuditEventRecord, 0, limit)
	for rows.Next() {
		var record AuditEventRecord
		if err := rows.Scan(&record.ID, &record.OccurredAt, &record.ActorKind, &record.Action, &record.Reason); err != nil {
			return nil, fmt.Errorf("accounts: scan audit event: %w", err)
		}
		records = append(records, record)
	}
	return records, rows.Err()
}
