package accounts

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// compile-time interface check
var _ RuntimeTaskStore = (*Store)(nil)

// Started records a new runtime task in the queued state. It validates the
// task and rejects any entry that carries raw URLs, paths, or credentials.
func (s *Store) Started(ctx context.Context, task RuntimeTask) error {
	if err := task.Validate(); err != nil {
		return err
	}

	now := time.Now().UTC()
	task.CreatedAt = now
	task.Version = 1

	_, err := s.pool.Exec(ctx, `
		INSERT INTO runtime_tasks (id, account_id, channel, operation, status, safe_label,
			retry_count, created_at, version)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (id) DO NOTHING`,
		task.ID, task.AccountID, task.Channel, task.Operation, TaskStatusQueued,
		nullString(task.SafeLabel), task.RetryCount, task.CreatedAt, task.Version,
	)
	if err != nil {
		return fmt.Errorf("runtime_task: insert started: %w", err)
	}

	return s.writeRuntimeEvent(ctx, RuntimeEvent{
		TaskID:     task.ID,
		AccountID:  task.AccountID,
		EventType:  EventTaskStarted,
		Severity:   SeverityInfo,
		SafeDetail: "",
		OccurredAt: now,
	})
}

// Transitioned records a state change and its event atomically. It rejects
// invalid transitions and is idempotent by task version. When the projection
// write fails the caller must treat the task as safely failed but never
// fabricate a completed state.
func (s *Store) Transitioned(ctx context.Context, task RuntimeTask, previous TaskStatus) error {
	if err := task.Validate(); err != nil {
		return err
	}
	if !previous.IsValid() {
		return fmt.Errorf("runtime_task: invalid previous status %q", previous)
	}
	allowed := previous.ValidTransitions()
	if allowed == nil || !allowed[task.Status] {
		return fmt.Errorf("runtime_task: disallowed transition %s → %s", previous, task.Status)
	}

	now := time.Now().UTC()
	eventType, severity := transitionEvent(task.Status, previous)

	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("runtime_task: begin transition: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentStatus string
	var currentVersion int64
	err = tx.QueryRow(ctx, `
		SELECT status, version FROM runtime_tasks WHERE id = $1 FOR UPDATE`,
		task.ID,
	).Scan(&currentStatus, &currentVersion)
	if err == pgx.ErrNoRows {
		return fmt.Errorf("runtime_task: task %s not found", task.ID)
	}
	if err != nil {
		return fmt.Errorf("runtime_task: lock task for transition: %w", err)
	}
	if currentStatus != string(previous) {
		return fmt.Errorf("runtime_task: status mismatch: expected %s, got %s", previous, currentStatus)
	}

	setClauses := []string{"status = $2", "version = version + 1"}
	args := []any{task.ID, task.Status}
	argIdx := 3

	if task.Status == TaskStatusRunning && task.StartedAt == nil {
		ts := now
		task.StartedAt = &ts
		setClauses = append(setClauses, fmt.Sprintf("started_at = $%d", argIdx))
		args = append(args, task.StartedAt)
		argIdx++
	}
	if task.Status.IsTerminal() {
		ts := now
		task.CompletedAt = &ts
		setClauses = append(setClauses, fmt.Sprintf("completed_at = $%d", argIdx))
		args = append(args, task.CompletedAt)
		argIdx++
	}
	if task.RetryCount > 0 {
		setClauses = append(setClauses, fmt.Sprintf("retry_count = $%d", argIdx))
		args = append(args, task.RetryCount)
		argIdx++
	}
	if task.FailureCode != "" {
		setClauses = append(setClauses, fmt.Sprintf("failure_code = $%d", argIdx))
		args = append(args, task.FailureCode)
		argIdx++
	}
	if task.SafeLabel != "" {
		setClauses = append(setClauses, fmt.Sprintf("safe_label = $%d", argIdx))
		args = append(args, task.SafeLabel)
		argIdx++
	}

	query := fmt.Sprintf(`UPDATE runtime_tasks SET %s WHERE id = $1 AND version = $%d`,
		strings.Join(setClauses, ", "), argIdx)
	args = append(args, currentVersion)

	tag, err := tx.Exec(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("runtime_task: update transition: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("runtime_task: optimistic lock failed for task %s", task.ID)
	}

	if err := writeRuntimeEventTx(ctx, tx, RuntimeEvent{
		TaskID:     task.ID,
		AccountID:  task.AccountID,
		EventType:  eventType,
		Severity:   severity,
		SafeDetail: safeTransitionDetail(task),
		OccurredAt: now,
	}); err != nil {
		return fmt.Errorf("runtime_task: write transition event: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("runtime_task: commit transition: %w", err)
	}
	return nil
}

// Completed records a terminal task state. It queries the current status
// from the database and then transitions to the terminal state.
func (s *Store) Completed(ctx context.Context, task RuntimeTask) error {
	if !task.Status.IsTerminal() {
		return fmt.Errorf("runtime_task: completed requires a terminal status, got %q", task.Status)
	}

	// Look up the current status to determine the correct previous state.
	var currentStatus string
	err := s.pool.QueryRow(ctx, `SELECT status FROM runtime_tasks WHERE id = $1`, task.ID).Scan(&currentStatus)
	if err == pgx.ErrNoRows {
		return fmt.Errorf("runtime_task: task %s not found", task.ID)
	}
	if err != nil {
		return fmt.Errorf("runtime_task: lookup current status: %w", err)
	}

	previous := TaskStatus(currentStatus)
	if !previous.IsValid() {
		return fmt.Errorf("runtime_task: unknown current status %q", currentStatus)
	}
	if previous.IsTerminal() {
		return fmt.Errorf("runtime_task: task %s already terminal (%s)", task.ID, currentStatus)
	}

	return s.Transitioned(ctx, task, previous)
}

// ListTasks returns a paginated, filtered view of runtime tasks. The
// caller must enforce authorisation scope; this query returns results for
// the requested filters without additional role checks.
func (s *Store) ListTasks(ctx context.Context, input ListRuntimeTasksInput) (RuntimeTaskPage, error) {
	input.Validate()

	var conditions []string
	var args []any
	argIdx := 1

	if input.AccountID != nil && *input.AccountID != "" {
		conditions = append(conditions, fmt.Sprintf("account_id = $%d", argIdx))
		args = append(args, *input.AccountID)
		argIdx++
	}
	if input.Status != nil {
		conditions = append(conditions, fmt.Sprintf("status = $%d", argIdx))
		args = append(args, *input.Status)
		argIdx++
	}
	if input.From != nil {
		conditions = append(conditions, fmt.Sprintf("created_at >= $%d", argIdx))
		args = append(args, *input.From)
		argIdx++
	}
	if input.To != nil {
		conditions = append(conditions, fmt.Sprintf("created_at <= $%d", argIdx))
		args = append(args, *input.To)
		argIdx++
	}

	whereClause := ""
	if len(conditions) > 0 {
		whereClause = "WHERE " + strings.Join(conditions, " AND ")
	}

	var total int
	countQuery := fmt.Sprintf("SELECT COUNT(*) FROM runtime_tasks %s", whereClause)
	if err := s.pool.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return RuntimeTaskPage{}, fmt.Errorf("runtime_task: count tasks: %w", err)
	}

	offset := input.Offset()
	perPage := input.PerPage

	dataQuery := fmt.Sprintf(`
		SELECT id, account_id, channel, operation, status, safe_label,
			retry_count, failure_code, created_at, started_at, completed_at, version
		FROM runtime_tasks %s
		ORDER BY created_at DESC
		LIMIT $%d OFFSET $%d`,
		whereClause, argIdx, argIdx+1)
	args = append(args, perPage+1, offset)

	rows, err := s.pool.Query(ctx, dataQuery, args...)
	if err != nil {
		return RuntimeTaskPage{}, fmt.Errorf("runtime_task: query tasks: %w", err)
	}
	defer rows.Close()

	var tasks []RuntimeTask
	for rows.Next() {
		var t RuntimeTask
		var safeLabel, failureCode *string
		if err := rows.Scan(
			&t.ID, &t.AccountID, &t.Channel, &t.Operation, &t.Status,
			&safeLabel, &t.RetryCount, &failureCode,
			&t.CreatedAt, &t.StartedAt, &t.CompletedAt, &t.Version,
		); err != nil {
			return RuntimeTaskPage{}, fmt.Errorf("runtime_task: scan task: %w", err)
		}
		if safeLabel != nil {
			t.SafeLabel = *safeLabel
		}
		if failureCode != nil {
			t.FailureCode = *failureCode
		}
		tasks = append(tasks, t)
	}
	if err := rows.Err(); err != nil {
		return RuntimeTaskPage{}, fmt.Errorf("runtime_task: iterate tasks: %w", err)
	}

	hasMore := len(tasks) > perPage
	if hasMore {
		tasks = tasks[:perPage]
	}

	return RuntimeTaskPage{
		Tasks:   tasks,
		Page:    input.Page,
		PerPage: perPage,
		Total:   total,
		HasMore: hasMore,
	}, nil
}

// ListEvents returns a paginated, filtered view of runtime events.
func (s *Store) ListEvents(ctx context.Context, input ListRuntimeEventsInput) (RuntimeEventPage, error) {
	input.Validate()

	var conditions []string
	var args []any
	argIdx := 1

	if input.AccountID != nil && *input.AccountID != "" {
		conditions = append(conditions, fmt.Sprintf("account_id = $%d", argIdx))
		args = append(args, *input.AccountID)
		argIdx++
	}
	if input.TaskID != nil && *input.TaskID != "" {
		conditions = append(conditions, fmt.Sprintf("task_id = $%d", argIdx))
		args = append(args, *input.TaskID)
		argIdx++
	}
	if input.EventType != nil && *input.EventType != "" {
		conditions = append(conditions, fmt.Sprintf("event_type = $%d", argIdx))
		args = append(args, *input.EventType)
		argIdx++
	}
	if input.Severity != nil && *input.Severity != "" {
		conditions = append(conditions, fmt.Sprintf("severity = $%d", argIdx))
		args = append(args, *input.Severity)
		argIdx++
	}
	if input.From != nil {
		conditions = append(conditions, fmt.Sprintf("occurred_at >= $%d", argIdx))
		args = append(args, *input.From)
		argIdx++
	}
	if input.To != nil {
		conditions = append(conditions, fmt.Sprintf("occurred_at <= $%d", argIdx))
		args = append(args, *input.To)
		argIdx++
	}

	whereClause := ""
	if len(conditions) > 0 {
		whereClause = "WHERE " + strings.Join(conditions, " AND ")
	}

	var total int
	countQuery := fmt.Sprintf("SELECT COUNT(*) FROM runtime_events %s", whereClause)
	if err := s.pool.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return RuntimeEventPage{}, fmt.Errorf("runtime_event: count events: %w", err)
	}

	offset := input.Offset()
	perPage := input.PerPage

	dataQuery := fmt.Sprintf(`
		SELECT id, task_id, account_id, event_type, severity, safe_detail, occurred_at
		FROM runtime_events %s
		ORDER BY occurred_at DESC
		LIMIT $%d OFFSET $%d`,
		whereClause, argIdx, argIdx+1)
	args = append(args, perPage+1, offset)

	rows, err := s.pool.Query(ctx, dataQuery, args...)
	if err != nil {
		return RuntimeEventPage{}, fmt.Errorf("runtime_event: query events: %w", err)
	}
	defer rows.Close()

	var events []RuntimeEvent
	for rows.Next() {
		var e RuntimeEvent
		var safeDetail *string
		if err := rows.Scan(
			&e.ID, &e.TaskID, &e.AccountID, &e.EventType, &e.Severity, &safeDetail, &e.OccurredAt,
		); err != nil {
			return RuntimeEventPage{}, fmt.Errorf("runtime_event: scan event: %w", err)
		}
		if safeDetail != nil {
			e.SafeDetail = *safeDetail
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return RuntimeEventPage{}, fmt.Errorf("runtime_event: iterate events: %w", err)
	}

	hasMore := len(events) > perPage
	if hasMore {
		events = events[:perPage]
	}

	return RuntimeEventPage{
		Events:  events,
		Page:    input.Page,
		PerPage: perPage,
		Total:   total,
		HasMore: hasMore,
	}, nil
}

// CleanupRetained removes runtime events older than the given cutoff and
// terminal tasks that have been complete for longer than the retention period.
// Returns the total number of rows removed.
func (s *Store) CleanupRetained(ctx context.Context, before time.Time) (int64, error) {
	var removed int64

	tag, err := s.pool.Exec(ctx, `DELETE FROM runtime_events WHERE occurred_at < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("runtime_task: cleanup events: %w", err)
	}
	removed += tag.RowsAffected()

	tag, err = s.pool.Exec(ctx, `
		DELETE FROM runtime_tasks
		WHERE completed_at IS NOT NULL AND completed_at < $1`, before)
	if err != nil {
		return removed, fmt.Errorf("runtime_task: cleanup tasks: %w", err)
	}
	removed += tag.RowsAffected()

	return removed, nil
}

// writeRuntimeEvent inserts an event through the pool directly.
func (s *Store) writeRuntimeEvent(ctx context.Context, event RuntimeEvent) error {
	if err := event.Validate(); err != nil {
		return err
	}
	return writeRuntimeEventTx(ctx, s.pool, event)
}

// writeRuntimeEventTx inserts an event within a transaction.
func writeRuntimeEventTx(ctx context.Context, db eventExecutor, event RuntimeEvent) error {
	_, err := db.Exec(ctx, `
		INSERT INTO runtime_events (task_id, account_id, event_type, severity, safe_detail, occurred_at)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		event.TaskID, event.AccountID, event.EventType, event.Severity, nullString(event.SafeDetail), event.OccurredAt,
	)
	if err != nil {
		return err
	}
	return nil
}

// transitionEvent maps a status transition to an event type and severity.
func transitionEvent(newStatus, previous TaskStatus) (RuntimeTaskEventType, RuntimeTaskEventSeverity) {
	switch newStatus {
	case TaskStatusRunning:
		return EventTaskRunning, SeverityInfo
	case TaskStatusAssembling:
		return EventTaskAssembling, SeverityInfo
	case TaskStatusCompleted:
		return EventTaskCompleted, SeverityInfo
	case TaskStatusFailed:
		return EventTaskFailed, SeverityError
	case TaskStatusCancelled:
		return EventTaskCancelled, SeverityWarning
	default:
		return RuntimeTaskEventType("task.transition." + string(newStatus)), SeverityInfo
	}
}

// safeTransitionDetail returns a safe description of the transition that
// never includes raw URLs, paths, or credentials.
func safeTransitionDetail(task RuntimeTask) string {
	detail := fmt.Sprintf("operation=%s channel=%s status=%s", task.Operation, task.Channel, task.Status)
	if task.SafeLabel != "" {
		detail += " label=" + task.SafeLabel
	}
	if task.FailureCode != "" {
		detail += " failure=" + task.FailureCode
	}
	return detail
}

// nullString returns nil when s is empty, otherwise &s. Used for nullable
// TEXT columns in PostgreSQL.
func nullString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
