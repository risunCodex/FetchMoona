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
	TaskStatusQueued    TaskStatus = "queued"
	TaskStatusActive    TaskStatus = "active"
	TaskStatusPaused    TaskStatus = "paused"
	TaskStatusCompleted TaskStatus = "completed"
	TaskStatusFailed    TaskStatus = "failed"
	TaskStatusCancelled TaskStatus = "cancelled"
	TaskStatusExpired   TaskStatus = "expired"
)

// IsTerminal reports whether the status is a final state.
func (s TaskStatus) IsTerminal() bool {
	switch s {
	case TaskStatusCompleted, TaskStatusFailed, TaskStatusCancelled, TaskStatusExpired:
		return true
	default:
		return false
	}
}

// IsValid reports whether s is a known status.
func (s TaskStatus) IsValid() bool {
	_, ok := taskStatusTransitions[s]
	return ok
}

// ValidTransitions returns the allowed next statuses from the given state.
// Terminal states return nil.
func (s TaskStatus) ValidTransitions() map[TaskStatus]bool {
	return taskStatusTransitions[s]
}

var taskStatusTransitions = map[TaskStatus]map[TaskStatus]bool{
	TaskStatusQueued:    {TaskStatusActive: true, TaskStatusCancelled: true, TaskStatusFailed: true, TaskStatusExpired: true},
	TaskStatusActive:    {TaskStatusCompleted: true, TaskStatusPaused: true, TaskStatusFailed: true, TaskStatusCancelled: true, TaskStatusExpired: true},
	TaskStatusPaused:    {TaskStatusActive: true, TaskStatusCancelled: true, TaskStatusFailed: true, TaskStatusExpired: true},
	TaskStatusCompleted: nil,
	TaskStatusFailed:    nil,
	TaskStatusCancelled: nil,
	TaskStatusExpired:   nil,
}

// RuntimeTask is the safe projection of a downloader/runtime task stored in
// PostgreSQL. It deliberately excludes raw source URLs, cookies, output paths,
// signed query strings, and request headers.
type RuntimeTask struct {
	ID          string
	UserID      string
	Channel     Channel
	Operation   string
	Status      TaskStatus
	SafeLabel   string
	RetryCount  int
	FailureCode string
	CreatedAt   time.Time
	StartedAt   *time.Time
	CompletedAt *time.Time
	Version     int64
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
	if strings.Contains(value, "://") {
		return fmt.Errorf("accounts: runtime field contains URL scheme")
	}
	if strings.HasPrefix(value, "/") || strings.HasPrefix(value, "./") || strings.HasPrefix(value, "../") {
		return fmt.Errorf("accounts: runtime field contains path prefix")
	}
	if strings.HasPrefix(value, "\\") || (len(value) >= 3 && value[1] == ':' && value[2] == '\\') {
		return fmt.Errorf("accounts: runtime field contains Windows path")
	}
	if strings.Contains(value, "\\") {
		return fmt.Errorf("accounts: runtime field contains backslash")
	}
	if len(value) > 256 {
		return fmt.Errorf("accounts: runtime field too long")
	}
	return nil
}

// Validate returns an error when the task carries data that must not be
// persisted in the projection.
func (t RuntimeTask) Validate() error {
	if t.ID == "" {
		return fmt.Errorf("accounts: missing task id")
	}
	if !validChannel(t.Channel) {
		return ErrInvalidChannel
	}
	if !t.Status.IsValid() {
		return fmt.Errorf("accounts: invalid task status %q", t.Status)
	}
	if t.SafeLabel != "" {
		if err := runtimeSafeField(t.SafeLabel); err != nil {
			return fmt.Errorf("accounts: safe_label: %w", err)
		}
	}
	if t.FailureCode != "" {
		if err := runtimeSafeField(t.FailureCode); err != nil {
			return fmt.Errorf("accounts: failure_code: %w", err)
		}
	}
	if t.Operation == "" || len(t.Operation) > 80 {
		return fmt.Errorf("accounts: invalid operation: %q", t.Operation)
	}
	return nil
}

// RuntimeTaskEventType categorises lifecycle and operational events.
type RuntimeTaskEventType string

const (
	TaskEventCreated   RuntimeTaskEventType = "created"
	TaskEventQueued    RuntimeTaskEventType = "queued"
	TaskEventStarted   RuntimeTaskEventType = "started"
	TaskEventPaused    RuntimeTaskEventType = "paused"
	TaskEventResumed   RuntimeTaskEventType = "resumed"
	TaskEventProgress  RuntimeTaskEventType = "progress"
	TaskEventCompleted RuntimeTaskEventType = "completed"
	TaskEventFailed    RuntimeTaskEventType = "failed"
	TaskEventCancelled RuntimeTaskEventType = "cancelled"
	TaskEventExpired   RuntimeTaskEventType = "expired"
	TaskEventRetry     RuntimeTaskEventType = "retry"
	TaskEventWarning   RuntimeTaskEventType = "warning"
	TaskEventError     RuntimeTaskEventType = "error"
)

// RuntimeTaskEventSeverity indicates the significance of an event.
type RuntimeTaskEventSeverity string

const (
	EventSeverityInfo    RuntimeTaskEventSeverity = "info"
	EventSeverityWarning RuntimeTaskEventSeverity = "warning"
	EventSeverityError   RuntimeTaskEventSeverity = "error"
)

// RuntimeEvent is an append-only record of a task or system lifecycle event.
type RuntimeEvent struct {
	ID         int64
	TaskID     string
	UserID     string
	EventType  RuntimeTaskEventType `json:"event_type"`
	Severity   RuntimeTaskEventSeverity
	SafeDetail string
	OccurredAt time.Time
}

// Validate returns an error when the event carries unsafe data.
func (e RuntimeEvent) Validate() error {
	if e.TaskID == "" {
		return fmt.Errorf("accounts: missing task id")
	}
	if e.EventType == "" {
		return fmt.Errorf("accounts: missing event type")
	}
	if e.SafeDetail != "" {
		if err := runtimeSafeField(e.SafeDetail); err != nil {
			return fmt.Errorf("accounts: event safe_detail: %w", err)
		}
	}
	return nil
}

// ListRuntimeTasksInput is a validated server-side query for runtime tasks.
type ListRuntimeTasksInput struct {
	Status    string
	UserID    *string
	Channel   string
	Operation string
	Page      int
	PerPage   int
}

// Validate clamps pagination bounds and rejects invalid filter values.
func (i *ListRuntimeTasksInput) Validate() {
	if i.Page < 1 {
		i.Page = 1
	}
	if i.PerPage < 1 {
		i.PerPage = defaultPerPage
	} else if i.PerPage > maxPerPage {
		i.PerPage = maxPerPage
	}
	if i.Status != "" {
		s := TaskStatus(i.Status)
		if !s.IsValid() {
			i.Status = ""
		}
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
	TaskID    string
	UserID    *string
	EventType string
	Severity  string
	Page      int
	PerPage   int
}

// Validate clamps pagination bounds and rejects invalid filter values.
func (i *ListRuntimeEventsInput) Validate() {
	if i.Page < 1 {
		i.Page = 1
	}
	if i.PerPage < 1 {
		i.PerPage = defaultPerPage
	} else if i.PerPage > maxPerPage {
		i.PerPage = maxPerPage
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
	Started(context.Context, RuntimeTask) error
	Transitioned(context.Context, RuntimeTask, TaskStatus) error
	Completed(context.Context, RuntimeTask) error
	ListTasks(context.Context, ListRuntimeTasksInput) (RuntimeTaskPage, error)
	ListEvents(context.Context, ListRuntimeEventsInput) (RuntimeEventPage, error)
	CleanupRetained(context.Context, time.Time) (int64, error)
}

// RuntimeMetrics contains safe aggregate metrics for operator monitoring.
type RuntimeMetrics struct {
	Active    int `json:"active"`
	Queued    int `json:"queued"`
	Completed int `json:"completed"`
	Failed    int `json:"failed"`
	Total     int `json:"total"`
}

const (
	defaultPage    = 1
	defaultPerPage = 20
	maxPerPage     = 100
)
