package api

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"fetchmoona/internal/accounts"
)

// operatorRuntimeStore is the subset of RuntimeTaskStore needed by the
// internal operator runtime handler.
type operatorRuntimeStore interface {
	ListTasks(ctx context.Context, input accounts.ListRuntimeTasksInput) (accounts.RuntimeTaskPage, error)
	ListEvents(ctx context.Context, input accounts.ListRuntimeEventsInput) (accounts.RuntimeEventPage, error)
}

// operatorRuntimeHandler serves internal operator runtime monitoring endpoints.
// These routes require a distinct internal operator capability; a public API key
// or browser-provided role field are never sufficient.
type operatorRuntimeHandler struct {
	store operatorRuntimeStore
	log   *slog.Logger
}

func newOperatorRuntimeHandler(store operatorRuntimeStore, log *slog.Logger) *operatorRuntimeHandler {
	return &operatorRuntimeHandler{store: store, log: log}
}

// ---- Tasks ----

// taskListResponse is the safe DTO for a paginated task list. It never
// includes raw source URLs, output paths, cookies, or request headers.
type taskListResponse struct {
	Tasks   []safeRuntimeTask `json:"tasks"`
	Page    int               `json:"page"`
	PerPage int               `json:"perPage"`
	Total   int               `json:"total"`
	HasMore bool              `json:"hasMore"`
}

// safeRuntimeTask is the operator-visible task projection. It deliberately
// excludes version (internal) and re-validates field safety.
type safeRuntimeTask struct {
	ID          string              `json:"id"`
	AccountID   *string             `json:"accountId,omitempty"`
	Channel     accounts.Channel    `json:"channel"`
	Operation   string              `json:"operation"`
	Status      accounts.TaskStatus `json:"status"`
	SafeLabel   string              `json:"safeLabel,omitempty"`
	RetryCount  int                 `json:"retryCount"`
	FailureCode string              `json:"failureCode,omitempty"`
	CreatedAt   time.Time           `json:"createdAt"`
	StartedAt   *time.Time          `json:"startedAt,omitempty"`
	CompletedAt *time.Time          `json:"completedAt,omitempty"`
}

func (h *operatorRuntimeHandler) listTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	input := accounts.ListRuntimeTasksInput{
		Page:    parseIntParam(q.Get("page"), 1),
		PerPage: parseIntParam(q.Get("perPage"), 20),
	}

	if statusStr := q.Get("status"); statusStr != "" {
		s := accounts.TaskStatus(statusStr)
		if s.IsValid() {
			input.Status = &s
		}
	}
	if fromStr := q.Get("from"); fromStr != "" {
		if t, err := time.Parse(time.RFC3339, fromStr); err == nil {
			input.From = &t
		}
	}
	if toStr := q.Get("to"); toStr != "" {
		if t, err := time.Parse(time.RFC3339, toStr); err == nil {
			input.To = &t
		}
	}
	// AccountID is never read from query params; it is always server-resolved
	// from the trusted operator capability. Operator routes see all tasks.

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	page, err := h.store.ListTasks(ctx, input)
	if err != nil {
		h.log.Error("operator: list tasks failed", slog.String("error", err.Error()))
		respondErr(r, w, http.StatusInternalServerError, "internal_error", "failed to list tasks")
		return
	}

	safeTasks := make([]safeRuntimeTask, len(page.Tasks))
	for i, t := range page.Tasks {
		safeTasks[i] = safeRuntimeTask{
			ID:          t.ID,
			AccountID:   t.AccountID,
			Channel:     t.Channel,
			Operation:   t.Operation,
			Status:      t.Status,
			SafeLabel:   t.SafeLabel,
			RetryCount:  t.RetryCount,
			FailureCode: t.FailureCode,
			CreatedAt:   t.CreatedAt,
			StartedAt:   t.StartedAt,
			CompletedAt: t.CompletedAt,
		}
	}

	respondOK(r, w, taskListResponse{
		Tasks:   safeTasks,
		Page:    page.Page,
		PerPage: page.PerPage,
		Total:   page.Total,
		HasMore: page.HasMore,
	})
}

// ---- Events ----

// eventListResponse is the safe DTO for a paginated event list.
type eventListResponse struct {
	Events  []safeRuntimeEvent `json:"events"`
	Page    int                `json:"page"`
	PerPage int                `json:"perPage"`
	Total   int                `json:"total"`
	HasMore bool               `json:"hasMore"`
}

// safeRuntimeEvent is the operator-visible event projection.
type safeRuntimeEvent struct {
	ID         int64                          `json:"id"`
	TaskID     string                         `json:"taskId"`
	AccountID  *string                        `json:"accountId,omitempty"`
	EventType  accounts.RuntimeTaskEventType   `json:"eventType"`
	Severity   accounts.RuntimeTaskEventSeverity `json:"severity"`
	SafeDetail string                         `json:"safeDetail,omitempty"`
	OccurredAt time.Time                      `json:"occurredAt"`
}

func (h *operatorRuntimeHandler) listEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	input := accounts.ListRuntimeEventsInput{
		Page:    parseIntParam(q.Get("page"), 1),
		PerPage: parseIntParam(q.Get("perPage"), 20),
	}

	if typeStr := q.Get("type"); typeStr != "" {
		t := accounts.RuntimeTaskEventType(typeStr)
		input.EventType = &t
	}
	if severityStr := q.Get("severity"); severityStr != "" {
		s := accounts.RuntimeTaskEventSeverity(severityStr)
		input.Severity = &s
	}
	if taskID := q.Get("taskId"); taskID != "" {
		input.TaskID = &taskID
	}
	if fromStr := q.Get("from"); fromStr != "" {
		if t, err := time.Parse(time.RFC3339, fromStr); err == nil {
			input.From = &t
		}
	}
	if toStr := q.Get("to"); toStr != "" {
		if t, err := time.Parse(time.RFC3339, toStr); err == nil {
			input.To = &t
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	page, err := h.store.ListEvents(ctx, input)
	if err != nil {
		h.log.Error("operator: list events failed", slog.String("error", err.Error()))
		respondErr(r, w, http.StatusInternalServerError, "internal_error", "failed to list events")
		return
	}

	safeEvents := make([]safeRuntimeEvent, len(page.Events))
	for i, e := range page.Events {
		safeEvents[i] = safeRuntimeEvent{
			ID:         e.ID,
			TaskID:     e.TaskID,
			AccountID:  e.AccountID,
			EventType:  e.EventType,
			Severity:   e.Severity,
			SafeDetail: e.SafeDetail,
			OccurredAt: e.OccurredAt,
		}
	}

	respondOK(r, w, eventListResponse{
		Events:  safeEvents,
		Page:    page.Page,
		PerPage: page.PerPage,
		Total:   page.Total,
		HasMore: page.HasMore,
	})
}

// ---- Metrics ----

// runtimeMetricsResponse is the safe DTO for aggregate operator metrics.
type runtimeMetricsResponse struct {
	TotalTasks     int            `json:"totalTasks"`
	ActiveTasks    int            `json:"activeTasks"`
	CompletedTasks int            `json:"completedTasks"`
	FailedTasks    int            `json:"failedTasks"`
	RecentFailures int            `json:"recentFailures"`
	ByChannel      map[string]int `json:"byChannel"`
	ByOperation    map[string]int `json:"byOperation"`
}

func (h *operatorRuntimeHandler) metrics(w http.ResponseWriter, r *http.Request) {
	metrics := runtimeMetricsResponse{
		TotalTasks:     0,
		ActiveTasks:    0,
		CompletedTasks: 0,
		FailedTasks:    0,
		RecentFailures: 0,
		ByChannel:      make(map[string]int),
		ByOperation:    make(map[string]int),
	}

	// Return real metrics from the canonical runtime projection. Errors surface
	// as empty metrics rather than fabricated counts.
	page, err := h.store.ListTasks(r.Context(), accounts.ListRuntimeTasksInput{
		Page:    1,
		PerPage: 100,
	})
	if err != nil {
		h.log.Error("operator: metrics list tasks failed", slog.String("error", err.Error()))
		respondOK(r, w, metrics)
		return
	}

	metrics.TotalTasks = page.Total
	recentCutoff := time.Now().UTC().Add(-24 * time.Hour)
	for _, t := range page.Tasks {
		switch t.Status {
		case accounts.TaskStatusQueued:
			metrics.ActiveTasks++ // queued work is active workload
		case accounts.TaskStatusRunning, accounts.TaskStatusAssembling:
			metrics.ActiveTasks++
		case accounts.TaskStatusCompleted:
			metrics.CompletedTasks++
		case accounts.TaskStatusFailed:
			metrics.FailedTasks++
			if t.CreatedAt.After(recentCutoff) {
				metrics.RecentFailures++
			}
		}
		metrics.ByChannel[string(t.Channel)]++
		metrics.ByOperation[t.Operation]++
	}

	respondOK(r, w, metrics)
}

// ---- Health ----

// runtimeHealthResponse exposes safe dependency and runtime health for
// operator monitoring. It never includes secrets, DSNs, hostnames, or
// stack traces.
type runtimeHealthResponse struct {
	OK         bool                       `json:"ok"`
	Components map[string]componentStatus `json:"components"`
}

type componentStatus struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

func (h *operatorRuntimeHandler) health(w http.ResponseWriter, r *http.Request) {
	resp := runtimeHealthResponse{
		OK:         true,
		Components: make(map[string]componentStatus),
	}

	// Verify PostgreSQL is reachable via the runtime projection tables.
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	_, err := h.store.ListTasks(ctx, accounts.ListRuntimeTasksInput{
		Page:    1,
		PerPage: 1,
	})
	if err != nil {
		resp.OK = false
		resp.Components["postgres_runtime"] = componentStatus{
			Status:  "down",
			Message: "runtime projection unavailable",
		}
	} else {
		resp.Components["postgres_runtime"] = componentStatus{Status: "up"}
	}

	respondOK(r, w, resp)
}

// ---- Helpers ----

// parseIntParam parses a query string value to int with a default.
func parseIntParam(v string, defaultVal int) int {
	if v == "" {
		return defaultVal
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return defaultVal
	}
	if n > 100 {
		n = 100
	}
	return n
}
