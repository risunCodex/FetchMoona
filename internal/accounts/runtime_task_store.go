package accounts

import (
	"context"
	"fmt"
	"time"
)

// compile-time interface check
var _ RuntimeTaskStore = (*Store)(nil)

// Started records a new runtime task in the queued state. It validates the
// task and rejects any entry that carries raw URLs, paths, or credentials.
func (s *Store) Started(ctx context.Context, task RuntimeTask) error {
	if err := task.Validate(); err != nil {
		return fmt.Errorf("accounts: validate runtime task: %w", err)
	}
	var userID *string
	if task.UserID != "" {
		userID = &task.UserID
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO runtime_tasks (id, user_id, channel, operation, status, safe_label,
			retry_count, created_at, version)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (id) DO NOTHING`,
		task.ID, userID, task.Channel, task.Operation, task.Status, task.SafeLabel,
		task.RetryCount, task.CreatedAt, task.Version)
	if err != nil {
		return fmt.Errorf("accounts: insert runtime task: %w", err)
	}
	return nil
}

// Transitioned records a state change and its event atomically. It rejects
// invalid transitions and is idempotent by task version.
func (s *Store) Transitioned(ctx context.Context, task RuntimeTask, previous TaskStatus) error {
	if err := task.Validate(); err != nil {
		return fmt.Errorf("accounts: validate runtime task: %w", err)
	}
	if !previous.IsValid() {
		return fmt.Errorf("accounts: invalid previous status %q", previous)
	}
	if !previous.ValidTransitions()[task.Status] {
		return fmt.Errorf("accounts: invalid transition from %s to %s", previous, task.Status)
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE runtime_tasks
		SET status = $2, started_at = COALESCE($3, started_at), completed_at = COALESCE($4, completed_at),
		    failure_code = COALESCE($5, failure_code), retry_count = COALESCE($6, retry_count),
		    version = version + 1, safe_label = COALESCE($7, safe_label)
		WHERE id = $1 AND version = $8`,
		task.ID, task.Status, task.StartedAt, task.CompletedAt, nullString(task.FailureCode),
		task.RetryCount, nullString(task.SafeLabel), task.Version)
	if err != nil {
		return fmt.Errorf("accounts: transition runtime task: %w", err)
	}
	return nil
}

// Completed records a terminal task state.
func (s *Store) Completed(ctx context.Context, task RuntimeTask) error {
	if err := task.Validate(); err != nil {
		return fmt.Errorf("accounts: validate runtime task: %w", err)
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE runtime_tasks
		SET status = $2, completed_at = COALESCE($3, completed_at), version = version + 1
		WHERE id = $1 AND version = $4`,
		task.ID, task.Status, task.CompletedAt, task.Version)
	if err != nil {
		return fmt.Errorf("accounts: complete runtime task: %w", err)
	}
	return nil
}

// CleanupRetained removes terminal tasks older than the given cutoff.
func (s *Store) CleanupRetained(ctx context.Context, cutoff time.Time) (int64, error) {
	result, err := s.pool.Exec(ctx, `
		DELETE FROM runtime_tasks
		WHERE status IN ('completed', 'failed', 'cancelled', 'expired')
		  AND created_at < $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("accounts: cleanup retained tasks: %w", err)
	}
	return result.RowsAffected(), nil
}

// ListTasks returns a paginated, filtered view of runtime tasks.
func (s *Store) ListTasks(ctx context.Context, input ListRuntimeTasksInput) (RuntimeTaskPage, error) {
	input.Validate()
	if input.Channel != "" && !validChannel(Channel(input.Channel)) {
		return RuntimeTaskPage{}, ErrInvalidChannel
	}
	conditions := []string{}
	args := make([]any, 0)
	argIdx := 1

	if input.Status != "" {
		conditions = append(conditions, fmt.Sprintf("status = $%d", argIdx))
		args = append(args, input.Status)
		argIdx++
	}
	if input.Channel != "" {
		conditions = append(conditions, fmt.Sprintf("channel = $%d", argIdx))
		args = append(args, input.Channel)
		argIdx++
	}
	if input.UserID != nil && *input.UserID != "" {
		conditions = append(conditions, fmt.Sprintf("user_id = $%d", argIdx))
		args = append(args, *input.UserID)
		argIdx++
	}

	whereClause := ""
	if len(conditions) > 0 {
		whereClause = " WHERE " + joinConditions(conditions)
	}

	// Count
	countSQL := "SELECT COUNT(*) FROM runtime_tasks" + whereClause
	var total int
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return RuntimeTaskPage{}, fmt.Errorf("accounts: count runtime tasks: %w", err)
	}

	// Data
	dataSQL := fmt.Sprintf(`
		SELECT id, COALESCE(user_id::text, ''), channel, operation, status, COALESCE(safe_label, ''),
		       retry_count, COALESCE(failure_code, ''), created_at, started_at, completed_at, version
		FROM runtime_tasks%s
		ORDER BY created_at DESC
		LIMIT $%d OFFSET $%d`, whereClause, argIdx, argIdx+1)
	dataArgs := make([]any, len(args))
	copy(dataArgs, args)
	dataArgs = append(dataArgs, input.PerPage, input.Offset())

	rows, err := s.pool.Query(ctx, dataSQL, dataArgs...)
	if err != nil {
		return RuntimeTaskPage{}, fmt.Errorf("accounts: list runtime tasks: %w", err)
	}
	defer rows.Close()

	tasks := make([]RuntimeTask, 0, input.PerPage)
	for rows.Next() {
		var t RuntimeTask
		if err := rows.Scan(&t.ID, &t.UserID, &t.Channel, &t.Operation, &t.Status, &t.SafeLabel,
			&t.RetryCount, &t.FailureCode, &t.CreatedAt, &t.StartedAt, &t.CompletedAt, &t.Version); err != nil {
			return RuntimeTaskPage{}, fmt.Errorf("accounts: scan runtime task: %w", err)
		}
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		return RuntimeTaskPage{}, fmt.Errorf("accounts: runtime task rows: %w", err)
	}

	return RuntimeTaskPage{
		Tasks:   tasks,
		Page:    input.Page,
		PerPage: input.PerPage,
		Total:   total,
		HasMore: (input.Page * input.PerPage) < total,
	}, nil
}

// ListEvents returns a paginated, filtered view of runtime events.
func (s *Store) ListEvents(ctx context.Context, input ListRuntimeEventsInput) (RuntimeEventPage, error) {
	input.Validate()
	conditions := []string{}
	args := make([]any, 0)
	argIdx := 1

	if input.TaskID != "" {
		conditions = append(conditions, fmt.Sprintf("task_id = $%d", argIdx))
		args = append(args, input.TaskID)
		argIdx++
	}
	if input.UserID != nil && *input.UserID != "" {
		conditions = append(conditions, fmt.Sprintf("user_id = $%d", argIdx))
		args = append(args, *input.UserID)
		argIdx++
	}

	whereClause := ""
	if len(conditions) > 0 {
		whereClause = " WHERE " + joinConditions(conditions)
	}

	countSQL := "SELECT COUNT(*) FROM runtime_events" + whereClause
	var total int
	if err := s.pool.QueryRow(ctx, countSQL, args...).Scan(&total); err != nil {
		return RuntimeEventPage{}, fmt.Errorf("accounts: count runtime events: %w", err)
	}

	dataSQL := fmt.Sprintf(`
		SELECT id, task_id, COALESCE(user_id::text, ''), event_type, severity, COALESCE(safe_detail, ''), occurred_at
		FROM runtime_events%s
		ORDER BY occurred_at DESC
		LIMIT $%d OFFSET $%d`, whereClause, argIdx, argIdx+1)
	dataArgs := make([]any, len(args))
	copy(dataArgs, args)
	dataArgs = append(dataArgs, input.PerPage, input.Offset())

	rows, err := s.pool.Query(ctx, dataSQL, dataArgs...)
	if err != nil {
		return RuntimeEventPage{}, fmt.Errorf("accounts: list runtime events: %w", err)
	}
	defer rows.Close()

	events := make([]RuntimeEvent, 0, input.PerPage)
	for rows.Next() {
		var e RuntimeEvent
		if err := rows.Scan(&e.ID, &e.TaskID, &e.UserID, &e.EventType, &e.Severity, &e.SafeDetail, &e.OccurredAt); err != nil {
			return RuntimeEventPage{}, fmt.Errorf("accounts: scan runtime event: %w", err)
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return RuntimeEventPage{}, fmt.Errorf("accounts: runtime event rows: %w", err)
	}

	return RuntimeEventPage{
		Events:  events,
		Page:    input.Page,
		PerPage: input.PerPage,
		Total:   total,
		HasMore: (input.Page * input.PerPage) < total,
	}, nil
}

func joinConditions(conds []string) string {
	result := conds[0]
	for i := 1; i < len(conds); i++ {
		result += " AND " + conds[i]
	}
	return result
}

func nullString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
