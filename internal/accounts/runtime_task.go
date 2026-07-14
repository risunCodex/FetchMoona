package accounts

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// TaskStatus represents the lifecycle state of a runtime task.
type TaskStatus string

const (
	TaskStatusQueued     TaskStatus = "queued"
	TaskStatusRunning    TaskStatus = "running"
	TaskStatusAssembling TaskStatus = "assembling"
	TaskStatusCompleted  TaskStatus = "completed"
	TaskStatusFailed     TaskStatus = "failed"
	TaskStatusCancelled  TaskStatus = "cancelled"
)

// IsTerminal reports whether the status is a final state.
func (s TaskStatus) IsTerminal() bool {
	switch s {
	case TaskStatusCompleted, TaskStatusFailed, TaskStatusCancelled:
		return true
	default:
		return false
	}
}

// IsValid reports whether s is a known status.
func (s TaskStatus) IsValid() bool {
	switch s {
	case TaskStatusQueued, TaskStatusRunning, TaskStatusAssembling,
		TaskStatusCompleted, TaskStatusFailed, TaskStatusCancelled:
		return true
	default:
		return false
	}
}

// ValidTransitions returns the allowed next statuses from the given state.
// Terminal states return nil.
func (s TaskStatus) ValidTransitions() map[TaskStatus]bool {
	switch s {
	case TaskStatusQueued:
		return map[TaskStatus]bool{TaskStatusRunning: true, TaskStatusCancelled: true}
	case TaskStatusRunning:
		return map[TaskStatus]bool{TaskStatusAssembling: true, TaskStatusCompleted: true, TaskStatusFailed: true, TaskStatusCancelled: true}
	case TaskStatusAssembling:
		return map[TaskStatus]bool{TaskStatusCompleted: true, TaskStatusFailed: true, TaskStatusCancelled: true}
	default:
		return nil
	}
}

// RuntimeTask is the safe projection of a downloader/runtime task stored in
// PostgreSQL. It deliberately excludes raw source URLs, cookies, output paths,
// signed query strings, and request headers.
type RuntimeTask struct {
	ID          string     `json:"id"`
	AccountID   *string    `json:"accountId,omitempty"`
	Channel     Channel    `json:"channel"`
	Operation   string     `json:"operation"`
	Status      TaskStatus `json:"status"`
	SafeLabel   string     `json:"safeLabel,omitempty"`
	RetryCount  int        `json:"retryCount"`
	FailureCode string     `json:"failureCode,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	StartedAt   *time.Time `json:"startedAt,omitempty"`
	CompletedAt *time.Time `json:"completedAt,omitempty"`
	Version     int64      `json:"-"`
}

// validateChannel returns true when c is a known channel.
func validChannel(c Channel) bool {
	switch c {
	case ChannelWeb, ChannelAPI, ChannelTelegram:
		return true
	default:
		return false
	}
}

// runtimeSafeField rejects values that contain URL-like or path-like patterns
// that should never appear in the runtime projection.
func runtimeSafeField(value string) error {
	if value == "" {
		return nil
	}
	if looksLikeURL(value) {
		return fmt.Errorf("runtime projection: field must not contain a URL")
	}
	if strings.Contains(value, `\`) || (strings.Count(value, "/") >= 2 && len(value) > 5) {
		return fmt.Errorf("runtime projection: field must not contain a filesystem path")
	}
	return nil
}

// Validate returns an error when the task carries data that must not be
// persisted in the projection.
func (t RuntimeTask) Validate() error {
	if t.ID == "" {
		return fmt.Errorf("runtime_task: id is required")
	}
	if !validChannel(t.Channel) {
		return fmt.Errorf("runtime_task: invalid channel %q", t.Channel)
	}
	if strings.TrimSpace(t.Operation) == "" {
		return fmt.Errorf("runtime_task: operation is required")
	}
	if !t.Status.IsValid() {
		return fmt.Errorf("runtime_task: invalid status %q", t.Status)
	}
	if err := runtimeSafeField(t.SafeLabel); err != nil {
		return fmt.Errorf("runtime_task: %w", err)
	}
	if err := runtimeSafeField(t.FailureCode); err != nil {
		return fmt.Errorf("runtime_task: %w", err)
	}
	return nil
}

// RuntimeTaskEventType categorises lifecycle and operational events.
type RuntimeTaskEventType string

const (
	EventTaskStarted     RuntimeTaskEventType = "task.started"
	EventTaskRunning     RuntimeTaskEventType = "task.running"
	EventTaskAssembling  RuntimeTaskEventType = "task.assembling"
	EventTaskCompleted   RuntimeTaskEventType = "task.completed"
	EventTaskFailed      RuntimeTaskEventType = "task.failed"
	EventTaskCancelled   RuntimeTaskEventType = "task.cancelled"
	EventTaskRetried     RuntimeTaskEventType = "task.retried"
	EventTaskEvicted     RuntimeTaskEventType = "task.evicted"
	EventSystemRetention RuntimeTaskEventType = "system.retention"
)

// RuntimeTaskEventSeverity indicates the significance of an event.
type RuntimeTaskEventSeverity string

const (
	SeverityInfo    RuntimeTaskEventSeverity = "info"
	SeverityWarning RuntimeTaskEventSeverity = "warning"
	SeverityError   RuntimeTaskEventSeverity = "error"
)

// RuntimeEvent is an append-only record of a task or system lifecycle event.
type RuntimeEvent struct {
	ID         int64                   `json:"id"`
	TaskID     string                  `json:"taskId"`
	AccountID  *string                 `json:"accountId,omitempty"`
	EventType  RuntimeTaskEventType    `json:"eventType"`
	Severity   RuntimeTaskEventSeverity `json:"severity"`
	SafeDetail string                  `json:"safeDetail,omitempty"`
	OccurredAt time.Time               `json:"occurredAt"`
}

// Validate returns an error when the event carries unsafe data.
func (e RuntimeEvent) Validate() error {
	if e.TaskID == "" {
		return fmt.Errorf("runtime_event: task_id is required")
	}
	if strings.TrimSpace(string(e.EventType)) == "" {
		return fmt.Errorf("runtime_event: event_type is required")
	}
	if err := runtimeSafeField(e.SafeDetail); err != nil {
		return fmt.Errorf("runtime_event: %w", err)
	}
	return nil
}

// ListRuntimeTasksInput is a validated server-side query for runtime tasks.
type ListRuntimeTasksInput struct {
	AccountID *string
	Page      int
	PerPage   int
	Status    *TaskStatus
	From      *time.Time
	To        *time.Time
}

// Validate clamps pagination bounds and rejects invalid filter values.
func (i *ListRuntimeTasksInput) Validate() {
	if i.Page < 1 {
		i.Page = 1
	}
	if i.PerPage < 1 {
		i.PerPage = 20
	}
	if i.PerPage > 100 {
		i.PerPage = 100
	}
	if i.Status != nil && !i.Status.IsValid() {
		i.Status = nil
	}
	if i.From != nil && i.To != nil && i.From.After(*i.To) {
		i.From, i.To = i.To, i.From
	}
}

// Offset returns the zero-indexed row offset for pagination.
func (i ListRuntimeTasksInput) Offset() int {
	return (i.Page - 1) * i.PerPage
}

// RuntimeTaskPage is a safe paginated task page.
type RuntimeTaskPage struct {
	Tasks   []RuntimeTask `json:"tasks"`
	Page    int           `json:"page"`
	PerPage int           `json:"perPage"`
	Total   int           `json:"total"`
	HasMore bool          `json:"hasMore"`
}

// ListRuntimeEventsInput is a validated server-side query for runtime events.
type ListRuntimeEventsInput struct {
	AccountID *string
	TaskID    *string
	Page      int
	PerPage   int
	EventType *RuntimeTaskEventType
	Severity  *RuntimeTaskEventSeverity
	From      *time.Time
	To        *time.Time
}

// Validate clamps pagination bounds and rejects invalid filter values.
func (i *ListRuntimeEventsInput) Validate() {
	if i.Page < 1 {
		i.Page = 1
	}
	if i.PerPage < 1 {
		i.PerPage = 20
	}
	if i.PerPage > 100 {
		i.PerPage = 100
	}
	if i.From != nil && i.To != nil && i.From.After(*i.To) {
		i.From, i.To = i.To, i.From
	}
}

// Offset returns the zero-indexed row offset for pagination.
func (i ListRuntimeEventsInput) Offset() int {
	return (i.Page - 1) * i.PerPage
}

// RuntimeEventPage is a safe paginated event page.
type RuntimeEventPage struct {
	Events  []RuntimeEvent `json:"events"`
	Page    int            `json:"page"`
	PerPage int            `json:"perPage"`
	Total   int            `json:"total"`
	HasMore bool           `json:"hasMore"`
}

// RuntimeTaskStore is the canonical persistence boundary for the runtime
// task and event projection. It exposes only safe fields and enforces
// idempotent transitions.
type RuntimeTaskStore interface {
	Started(ctx context.Context, task RuntimeTask) error
	Transitioned(ctx context.Context, task RuntimeTask, previous TaskStatus) error
	Completed(ctx context.Context, task RuntimeTask) error

	ListTasks(ctx context.Context, input ListRuntimeTasksInput) (RuntimeTaskPage, error)
	ListEvents(ctx context.Context, input ListRuntimeEventsInput) (RuntimeEventPage, error)

	CleanupRetained(ctx context.Context, before time.Time) (int64, error)
}

// RuntimeMetrics contains safe aggregate metrics for operator monitoring.
type RuntimeMetrics struct {
	TotalTasks     int            `json:"totalTasks"`
	ActiveTasks    int            `json:"activeTasks"`
	CompletedTasks int            `json:"completedTasks"`
	FailedTasks    int            `json:"failedTasks"`
	RecentFailures int            `json:"recentFailures"`
	ByChannel      map[Channel]int `json:"byChannel"`
	ByOperation    map[string]int  `json:"byOperation"`
}

const (
	defaultTaskPerPage  = 20
	maxTaskPerPage      = 100
	defaultEventPerPage = 20
	maxEventPerPage     = 100
	retentionDays       = 30
)
