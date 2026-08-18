package accounts

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"testing"
	"time"
)

const seededSessionVersion int64 = 7

var seededSecurityChangedAt = time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)

type mutationUserState struct {
	PasswordHash      string
	Plan              Plan
	DailyQuotaLimit   int
	Status            UserStatus
	SessionVersion    int64
	SecurityChangedAt time.Time
}

func createMutationTestUser(ctx context.Context, t *testing.T, store *Store) User {
	t.Helper()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	user, err := store.CreateUser(
		ctx,
		fmt.Sprintf("mutation-%s@example.com", suffix),
		"mut_"+suffix,
		"original-password-hash",
	)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if _, err := store.pool.Exec(ctx, `
		UPDATE users
		SET session_version = $2, security_changed_at = $3
		WHERE id = $1`, user.ID, seededSessionVersion, seededSecurityChangedAt); err != nil {
		t.Fatalf("seed session authority: %v", err)
	}
	return user
}

func deleteMutationTestUser(ctx context.Context, t *testing.T, store *Store, userID string) {
	t.Helper()
	if _, err := store.pool.Exec(ctx, `DELETE FROM audit_events WHERE actor_user_id = $1 OR target_user_id = $1`, userID); err != nil {
		t.Errorf("delete mutation audit events: %v", err)
	}
	if _, err := store.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID); err != nil {
		t.Errorf("delete mutation user: %v", err)
	}
}

func readMutationUserState(ctx context.Context, t *testing.T, store *Store, userID string) mutationUserState {
	t.Helper()
	var state mutationUserState
	if err := store.pool.QueryRow(ctx, `
		SELECT password_hash, plan, daily_quota_limit, status,
		       session_version, security_changed_at
		FROM users
		WHERE id = $1`, userID).Scan(
		&state.PasswordHash,
		&state.Plan,
		&state.DailyQuotaLimit,
		&state.Status,
		&state.SessionVersion,
		&state.SecurityChangedAt,
	); err != nil {
		t.Fatalf("read mutation user state: %v", err)
	}
	return state
}

func countMutationAudits(ctx context.Context, t *testing.T, store *Store, userID, action string) int {
	t.Helper()
	var count int
	if err := store.pool.QueryRow(ctx, `
		SELECT count(*)
		FROM audit_events
		WHERE target_user_id = $1 AND action = $2`, userID, action).Scan(&count); err != nil {
		t.Fatalf("count mutation audits: %v", err)
	}
	return count
}

func mutationAudit(userID string) AuditEvent {
	return AuditEvent{
		ActorKind:    "system",
		TargetUserID: userID,
		Reason:       "session authority integration test",
	}
}

func TestSecurityMutationsIncrementSessionAuthorityOnce(t *testing.T) {
	store, closeStore := openTestStore(t)
	defer closeStore()
	ctx := context.Background()

	t.Run("password", func(t *testing.T) {
		user := createMutationTestUser(ctx, t, store)
		defer deleteMutationTestUser(ctx, t, store, user.ID)
		before := readMutationUserState(ctx, t, store, user.ID)

		if err := store.UpdatePassword(ctx, user.ID, "replacement-password-hash", mutationAudit(user.ID)); err != nil {
			t.Fatalf("UpdatePassword: %v", err)
		}

		after := readMutationUserState(ctx, t, store, user.ID)
		if after.PasswordHash != "replacement-password-hash" {
			t.Fatalf("password hash = %q, want replacement hash", after.PasswordHash)
		}
		assertAuthorityIncrement(t, before, after)
		if got := countMutationAudits(ctx, t, store, user.ID, "user.password.update"); got != 1 {
			t.Fatalf("password audit count = %d, want 1", got)
		}
	})

	t.Run("plan", func(t *testing.T) {
		user := createMutationTestUser(ctx, t, store)
		defer deleteMutationTestUser(ctx, t, store, user.ID)
		before := readMutationUserState(ctx, t, store, user.ID)

		if err := store.SetUserPlan(ctx, user.ID, PlanPremium, mutationAudit(user.ID)); err != nil {
			t.Fatalf("SetUserPlan: %v", err)
		}

		after := readMutationUserState(ctx, t, store, user.ID)
		if after.Plan != PlanPremium || after.DailyQuotaLimit != DefaultQuota(PlanPremium) {
			t.Fatalf("plan state = (%q, %d), want (%q, %d)", after.Plan, after.DailyQuotaLimit, PlanPremium, DefaultQuota(PlanPremium))
		}
		assertAuthorityIncrement(t, before, after)
		if got := countMutationAudits(ctx, t, store, user.ID, "user.plan.set"); got != 1 {
			t.Fatalf("plan audit count = %d, want 1", got)
		}
	})

	t.Run("status", func(t *testing.T) {
		user := createMutationTestUser(ctx, t, store)
		defer deleteMutationTestUser(ctx, t, store, user.ID)
		before := readMutationUserState(ctx, t, store, user.ID)

		if err := store.SetUserStatus(ctx, user.ID, UserSuspended, mutationAudit(user.ID)); err != nil {
			t.Fatalf("SetUserStatus: %v", err)
		}

		after := readMutationUserState(ctx, t, store, user.ID)
		if after.Status != UserSuspended {
			t.Fatalf("status = %q, want %q", after.Status, UserSuspended)
		}
		assertAuthorityIncrement(t, before, after)
		if got := countMutationAudits(ctx, t, store, user.ID, "user.status.set"); got != 1 {
			t.Fatalf("status audit count = %d, want 1", got)
		}
	})
}

func TestSecurityMutationsPreserveUnchangedAndValidationSemantics(t *testing.T) {
	store, closeStore := openTestStore(t)
	defer closeStore()
	ctx := context.Background()
	user := createMutationTestUser(ctx, t, store)
	defer deleteMutationTestUser(ctx, t, store, user.ID)
	before := readMutationUserState(ctx, t, store, user.ID)

	if err := store.SetUserPlan(ctx, user.ID, PlanFree, mutationAudit(user.ID)); !errors.Is(err, ErrUserPlanUnchanged) {
		t.Fatalf("SetUserPlan unchanged error = %v, want ErrUserPlanUnchanged", err)
	}
	if err := store.SetUserStatus(ctx, user.ID, UserActive, mutationAudit(user.ID)); !errors.Is(err, ErrUserStatusUnchanged) {
		t.Fatalf("SetUserStatus unchanged error = %v, want ErrUserStatusUnchanged", err)
	}
	if err := store.SetUserPlan(ctx, user.ID, Plan("invalid"), mutationAudit(user.ID)); !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("SetUserPlan invalid error = %v, want ErrInvalidPlan", err)
	}
	if err := store.SetUserStatus(ctx, user.ID, UserStatus("invalid"), mutationAudit(user.ID)); !errors.Is(err, ErrInvalidUserStatus) {
		t.Fatalf("SetUserStatus invalid error = %v, want ErrInvalidUserStatus", err)
	}
	if err := store.UpdatePassword(ctx, user.ID, "", mutationAudit(user.ID)); err == nil {
		t.Fatal("UpdatePassword empty hash returned nil error")
	}

	missingUserID := "00000000-0000-0000-0000-000000000000"
	missingAudit := mutationAudit(missingUserID)
	if err := store.UpdatePassword(ctx, missingUserID, "replacement-password-hash", missingAudit); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("UpdatePassword missing user error = %v, want ErrUserNotFound", err)
	}
	if err := store.SetUserPlan(ctx, missingUserID, PlanPremium, missingAudit); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("SetUserPlan missing user error = %v, want ErrUserNotFound", err)
	}
	if err := store.SetUserStatus(ctx, missingUserID, UserSuspended, missingAudit); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("SetUserStatus missing user error = %v, want ErrUserNotFound", err)
	}
	if err := store.UpdatePassword(ctx, "not-a-uuid", "replacement-password-hash", AuditEvent{}); !errors.Is(err, ErrInvalidUserID) {
		t.Fatalf("UpdatePassword invalid user ID error = %v, want ErrInvalidUserID", err)
	}
	if err := store.SetUserPlan(ctx, "not-a-uuid", PlanPremium, AuditEvent{}); !errors.Is(err, ErrInvalidUserID) {
		t.Fatalf("SetUserPlan invalid user ID error = %v, want ErrInvalidUserID", err)
	}
	if err := store.SetUserStatus(ctx, "not-a-uuid", UserSuspended, AuditEvent{}); !errors.Is(err, ErrInvalidUserID) {
		t.Fatalf("SetUserStatus invalid user ID error = %v, want ErrInvalidUserID", err)
	}

	after := readMutationUserState(ctx, t, store, user.ID)
	if after != before {
		t.Fatalf("unchanged or invalid mutation changed user state:\nbefore: %+v\nafter:  %+v", before, after)
	}
	for _, action := range []string{"user.password.update", "user.plan.set", "user.status.set"} {
		if got := countMutationAudits(ctx, t, store, user.ID, action); got != 0 {
			t.Fatalf("%s audit count = %d, want 0", action, got)
		}
	}
}

func TestConcurrentPlanMutationLocksBeforeUnchangedCheck(t *testing.T) {
	store, closeStore := openTestStore(t)
	defer closeStore()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	user := createMutationTestUser(ctx, t, store)
	defer deleteMutationTestUser(context.Background(), t, store, user.ID)
	before := readMutationUserState(ctx, t, store, user.ID)

	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- store.SetUserPlan(ctx, user.ID, PlanPremium, mutationAudit(user.ID))
		}()
	}
	close(start)

	succeeded := 0
	unchanged := 0
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrUserPlanUnchanged):
			unchanged++
		default:
			t.Fatalf("concurrent SetUserPlan error = %v", err)
		}
	}
	if succeeded != 1 || unchanged != 1 {
		t.Fatalf("concurrent outcomes = %d success, %d unchanged; want one each", succeeded, unchanged)
	}

	after := readMutationUserState(ctx, t, store, user.ID)
	if after.Plan != PlanPremium {
		t.Fatalf("plan = %q, want %q", after.Plan, PlanPremium)
	}
	assertAuthorityIncrement(t, before, after)
	if got := countMutationAudits(ctx, t, store, user.ID, "user.plan.set"); got != 1 {
		t.Fatalf("plan audit count = %d, want 1", got)
	}
}

func TestSecurityMutationAuditFailureRollsBackAuthorityAndData(t *testing.T) {
	store, closeStore := openTestStore(t)
	defer closeStore()
	ctx := context.Background()

	tests := []struct {
		name   string
		action string
		mutate func(User, AuditEvent) error
	}{
		{
			name:   "password",
			action: "user.password.update",
			mutate: func(user User, audit AuditEvent) error {
				return store.UpdatePassword(ctx, user.ID, "replacement-password-hash", audit)
			},
		},
		{
			name:   "plan",
			action: "user.plan.set",
			mutate: func(user User, audit AuditEvent) error {
				return store.SetUserPlan(ctx, user.ID, PlanPremium, audit)
			},
		},
		{
			name:   "status",
			action: "user.status.set",
			mutate: func(user User, audit AuditEvent) error {
				return store.SetUserStatus(ctx, user.ID, UserSuspended, audit)
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			user := createMutationTestUser(ctx, t, store)
			defer deleteMutationTestUser(ctx, t, store, user.ID)
			before := readMutationUserState(ctx, t, store, user.ID)
			audit := mutationAudit(user.ID)
			audit.Metadata = map[string]any{"unsupported": make(chan int)}

			if err := test.mutate(user, audit); err == nil {
				t.Fatal("mutation with unwritable audit metadata returned nil error")
			}

			after := readMutationUserState(ctx, t, store, user.ID)
			if after != before {
				t.Fatalf("audit failure did not roll back user state:\nbefore: %+v\nafter:  %+v", before, after)
			}
			if got := countMutationAudits(ctx, t, store, user.ID, test.action); got != 0 {
				t.Fatalf("audit count after rollback = %d, want 0", got)
			}
		})
	}
}

func assertAuthorityIncrement(t *testing.T, before, after mutationUserState) {
	t.Helper()
	if after.SessionVersion != before.SessionVersion+1 {
		t.Fatalf("session version = %d, want %d", after.SessionVersion, before.SessionVersion+1)
	}
	if !after.SecurityChangedAt.After(before.SecurityChangedAt) {
		t.Fatalf("security changed at = %s, want after %s", after.SecurityChangedAt, before.SecurityChangedAt)
	}
}
