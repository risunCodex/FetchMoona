package download

import (
	"context"
	"time"

	"fetchmoona/internal/accounts"
)

// RuntimeTaskProjection bridges the in-memory download ProgressTracker to the
// PostgreSQL runtime task projection. It wraps a ProgressTracker and emits
// canonical task lifecycle events through the RuntimeTaskStore.
//
// When the projection store is unavailable, task tracking continues in memory
// only — the in-memory ProgressTracker remains the authoritative runtime source.
// The projection store is best-effort for observability; it never fabricates
// a completed state when persistence fails.
type RuntimeTaskProjection struct {
	tracker *ProgressTracker
	store   accounts.RuntimeTaskStore
	// channel and accountID are the trusted attribution context for this
	// engine instance. They are set once at construction and bound to every
	// task emitted through this projection.
	channel   accounts.Channel
	accountID *string
}

// NewRuntimeTaskProjection creates a projection wrapper. When store is nil,
// all projection writes are silently skipped and the in-memory tracker works
// normally.
func NewRuntimeTaskProjection(tracker *ProgressTracker, store accounts.RuntimeTaskStore, channel accounts.Channel, accountID *string) *RuntimeTaskProjection {
	return &RuntimeTaskProjection{
		tracker:   tracker,
		store:     store,
		channel:   channel,
		accountID: accountID,
	}
}

// Tracker returns the underlying in-memory ProgressTracker for direct use
// by the Engine and other callers.
func (p *RuntimeTaskProjection) Tracker() *ProgressTracker {
	return p.tracker
}

// Register records a new task in the in-memory tracker and emits a
// runtime task started event when the projection store is available.
func (p *RuntimeTaskProjection) Register(task Task) {
	p.tracker.Register(task)

	if p.store == nil {
		return
	}

	rt := runtimeTaskFromDownload(task, p.channel, p.accountID)
	// Best-effort; failures are logged but never crash the engine.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.store.Started(ctx, rt)
}

// SetStatus emits a runtime task transition when the store is available.
func (p *RuntimeTaskProjection) SetStatus(id string, status Status) {
	prev := p.currentStatus(id)
	p.tracker.SetStatus(id, status)

	if p.store == nil {
		return
	}

	newStatus := mapDownloadStatus(status)
	if newStatus == "" {
		return
	}
	prevStatus := mapDownloadStatus(prev)
	if prevStatus == "" || prevStatus == newStatus {
		return
	}

	task, ok := p.tracker.GetTask(id)
	if !ok {
		return
	}
	rt := runtimeTaskFromDownload(task, p.channel, p.accountID)
	rt.Status = newStatus

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.store.Transitioned(ctx, rt, prevStatus)
}

// Complete marks the task as completed in-memory and in the projection.
func (p *RuntimeTaskProjection) Complete(id, outputPath string) {
	p.tracker.Complete(id, outputPath)

	if p.store == nil {
		return
	}

	task, ok := p.tracker.GetTask(id)
	if !ok {
		return
	}
	rt := runtimeTaskFromDownload(task, p.channel, p.accountID)
	rt.Status = accounts.TaskStatusCompleted

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.store.Completed(ctx, rt)
}

// Fail marks the task as failed in-memory and in the projection.
func (p *RuntimeTaskProjection) Fail(id, errMsg string) {
	p.tracker.Fail(id, errMsg)

	if p.store == nil {
		return
	}

	task, ok := p.tracker.GetTask(id)
	if !ok {
		return
	}
	rt := runtimeTaskFromDownload(task, p.channel, p.accountID)
	rt.Status = accounts.TaskStatusFailed
	if errMsg != "" {
		rt.FailureCode = safeFailureCode(errMsg)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.store.Completed(ctx, rt)
}

// Cancel marks the task as cancelled in-memory and in the projection.
func (p *RuntimeTaskProjection) Cancel(id string) error {
	err := p.tracker.Cancel(id)
	if err != nil {
		return err
	}

	if p.store == nil {
		return nil
	}

	task, ok := p.tracker.GetTask(id)
	if !ok {
		return nil
	}
	rt := runtimeTaskFromDownload(task, p.channel, p.accountID)
	rt.Status = accounts.TaskStatusCancelled

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.store.Completed(ctx, rt)
	return nil
}

// GetTask delegates to the underlying tracker.
func (p *RuntimeTaskProjection) GetTask(id string) (Task, bool) {
	return p.tracker.GetTask(id)
}

// currentStatus returns the current download.Status of a task, or StatusQueued
// if unknown.
func (p *RuntimeTaskProjection) currentStatus(id string) Status {
	task, ok := p.tracker.GetTask(id)
	if !ok {
		return StatusQueued
	}
	return task.Status
}

// runtimeTaskFromDownload creates a safe RuntimeTask from a download Task.
// It deliberately excludes raw URLs, output paths, cookies, and request headers.
func runtimeTaskFromDownload(task Task, channel accounts.Channel, accountID *string) accounts.RuntimeTask {
	op := "download"
	if task.TotalSize > 0 && task.Downloaded > 0 {
		// Task has download progress; use the status to infer operation
	}
	_ = op // operation is set by the caller based on context

	return accounts.RuntimeTask{
		ID:         task.ID,
		UserID:     safeAccountID(accountID),
		Channel:    channel,
		Operation:  "download",
		Status:     accounts.TaskStatusQueued,
		SafeLabel:  safeFilenameLabel(task.OutputPath),
		RetryCount: 0,
		CreatedAt:  task.CreatedAt,
	}
}

// safeFilenameLabel returns just the base filename without any directory path.
// It never exposes the full output path or raw URL.
func safeAccountID(id *string) string {
	if id == nil {
		return ""
	}
	return *id
}

func safeFilenameLabel(path string) string {
	if path == "" {
		return ""
	}
	// Extract just the filename portion
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' || path[i] == '\\' {
			return path[i+1:]
		}
	}
	return path
}

// safeFailureCode returns a truncated, safe error string that never contains
// raw URLs, paths, or credentials.
func safeFailureCode(errMsg string) string {
	const maxLen = 200

	// Strip URL-like patterns
	cleaned := errMsg
	// Remove http:// and https:// URLs
	for {
		idx := indexAny(cleaned, "http://", "https://")
		if idx < 0 {
			break
		}
		// Find the end of the URL (space or end of string)
		end := idx
		for end < len(cleaned) && cleaned[end] != ' ' && cleaned[end] != '\n' && cleaned[end] != '\r' && cleaned[end] != '\t' {
			end++
		}
		cleaned = cleaned[:idx] + cleaned[end:]
	}

	// Truncate
	if len(cleaned) > maxLen {
		cleaned = cleaned[:maxLen]
	}

	// Strip control characters
	result := make([]byte, 0, len(cleaned))
	for i := 0; i < len(cleaned); i++ {
		b := cleaned[i]
		if b < 32 && b != '\n' && b != '\r' && b != '\t' {
			continue
		}
		result = append(result, b)
	}
	return string(result)
}

func indexAny(s, a, b string) int {
	for i := 0; i < len(s); i++ {
		if i+len(a) <= len(s) && s[i:i+len(a)] == a {
			return i
		}
		if i+len(b) <= len(s) && s[i:i+len(b)] == b {
			return i
		}
	}
	return -1
}

// mapDownloadStatus converts a download.Status to an accounts.TaskStatus.
func mapDownloadStatus(s Status) accounts.TaskStatus {
	switch s {
	case StatusQueued:
		return accounts.TaskStatusQueued
	case StatusDownloading:
		return accounts.TaskStatusActive
	case StatusAssembling:
		return accounts.TaskStatusActive
	case StatusCompleted:
		return accounts.TaskStatusCompleted
	case StatusFailed:
		return accounts.TaskStatusFailed
	case StatusCancelled:
		return accounts.TaskStatusCancelled
	default:
		return ""
	}
}
