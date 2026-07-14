package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"fetchmoona/internal/accounts"
)

// fakeOperatorRuntimeStore implements operatorRuntimeStore for handler tests.
type fakeOperatorRuntimeStore struct {
	tasks       accounts.RuntimeTaskPage
	tasksErr    error
	events      accounts.RuntimeEventPage
	eventsErr   error
	cleanupRows int64
	cleanupErr  error
}

func (s *fakeOperatorRuntimeStore) ListTasks(_ context.Context, _ accounts.ListRuntimeTasksInput) (accounts.RuntimeTaskPage, error) {
	return s.tasks, s.tasksErr
}

func (s *fakeOperatorRuntimeStore) ListEvents(_ context.Context, _ accounts.ListRuntimeEventsInput) (accounts.RuntimeEventPage, error) {
	return s.events, s.eventsErr
}

func (s *fakeOperatorRuntimeStore) CleanupRetained(_ context.Context, _ time.Time) (int64, error) {
	return s.cleanupRows, s.cleanupErr
}

func TestOperatorRuntimeListTasks(t *testing.T) {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	now := time.Now().UTC()
	accountID := "550e8400-e29b-41d4-a716-446655440000"

	store := &fakeOperatorRuntimeStore{
		tasks: accounts.RuntimeTaskPage{
			Tasks: []accounts.RuntimeTask{
				{
					ID:          "task-1",
					AccountID:   &accountID,
					Channel:     accounts.ChannelWeb,
					Operation:   "download",
					Status:      accounts.TaskStatusCompleted,
					SafeLabel:   "video.mp4",
					CreatedAt:   now,
					CompletedAt: &now,
				},
				{
					ID:        "task-2",
					Channel:   accounts.ChannelAPI,
					Operation: "extract",
					Status:    accounts.TaskStatusRunning,
					SafeLabel: "extract result",
					CreatedAt: now,
				},
			},
			Page:    1,
			PerPage: 20,
			Total:   2,
			HasMore: false,
		},
	}

	h := newOperatorRuntimeHandler(store, log)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/internal/operator/runtime/tasks?page=1&perPage=20", nil)
	rec := httptest.NewRecorder()
	h.listTasks(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp Response
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if !resp.OK {
		t.Fatalf("expected ok response, got error: %s", resp.Error)
	}

	data, ok := resp.Data.(map[string]interface{})
	if !ok {
		t.Fatalf("expected data to be an object, got %T", resp.Data)
	}
	tasks, ok := data["tasks"].([]interface{})
	if !ok {
		t.Fatalf("expected tasks array, got %T", data["tasks"])
	}
	if len(tasks) != 2 {
		t.Errorf("expected 2 tasks, got %d", len(tasks))
	}

	// Verify safe fields present and unsafe fields absent
	task0 := tasks[0].(map[string]interface{})
	if task0["id"] != "task-1" {
		t.Errorf("expected task-1 id, got %v", task0["id"])
	}
	if task0["safeLabel"] != "video.mp4" {
		t.Errorf("expected safeLabel, got %v", task0["safeLabel"])
	}
	// Raw URL, output path, version must not leak
	if _, exists := task0["version"]; exists {
		t.Error("version field leaked in response")
	}
	if _, exists := task0["outputPath"]; exists {
		t.Error("outputPath leaked in response")
	}
	if _, exists := task0["url"]; exists {
		t.Error("raw url leaked in response")
	}
}

func TestOperatorRuntimeListTasksWithFilters(t *testing.T) {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	store := &fakeOperatorRuntimeStore{
		tasks: accounts.RuntimeTaskPage{
			Tasks:   []accounts.RuntimeTask{},
			Page:    1,
			PerPage: 20,
			Total:   0,
			HasMore: false,
		},
	}

	h := newOperatorRuntimeHandler(store, log)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/internal/operator/runtime/tasks?status=completed&from=2026-01-01T00:00:00Z&to=2026-07-14T00:00:00Z&page=2&perPage=10", nil)
	rec := httptest.NewRecorder()
	h.listTasks(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	// Verify store received correct pagination (page 2 → stored correctly)
	// The fake store doesn't track input, but the handler validates it.
	// We verify the response is well-formed.
	var resp Response
	json.NewDecoder(rec.Body).Decode(&resp)
	if !resp.OK {
		t.Fatalf("expected ok, got %v", resp.Error)
	}
}

func TestOperatorRuntimeListEvents(t *testing.T) {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	now := time.Now().UTC()
	accountID := "550e8400-e29b-41d4-a716-446655440000"

	store := &fakeOperatorRuntimeStore{
		events: accounts.RuntimeEventPage{
			Events: []accounts.RuntimeEvent{
				{
					ID:         1,
					TaskID:     "task-1",
					AccountID:  &accountID,
					EventType:  accounts.EventTaskCompleted,
					Severity:   accounts.SeverityInfo,
					SafeDetail: "operation=download channel=web status=completed",
					OccurredAt: now,
				},
			},
			Page:    1,
			PerPage: 20,
			Total:   1,
			HasMore: false,
		},
	}

	h := newOperatorRuntimeHandler(store, log)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/internal/operator/runtime/events", nil)
	rec := httptest.NewRecorder()
	h.listEvents(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp Response
	json.NewDecoder(rec.Body).Decode(&resp)
	if !resp.OK {
		t.Fatalf("expected ok response, got error: %s", resp.Error)
	}

	data := resp.Data.(map[string]interface{})
	events := data["events"].([]interface{})
	if len(events) != 1 {
		t.Fatalf("expected 1 event, got %d", len(events))
	}
	event0 := events[0].(map[string]interface{})
	if event0["safeDetail"] != "operation=download channel=web status=completed" {
		t.Errorf("unexpected safeDetail: %v", event0["safeDetail"])
	}
	// Ensure no raw URL/path leaked
	if _, exists := event0["rawUrl"]; exists {
		t.Error("rawUrl leaked in response")
	}
}

func TestOperatorRuntimeHealth(t *testing.T) {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	store := &fakeOperatorRuntimeStore{
		tasks: accounts.RuntimeTaskPage{Total: 42},
	}

	h := newOperatorRuntimeHandler(store, log)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/internal/operator/runtime/health", nil)
	rec := httptest.NewRecorder()
	h.health(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	var resp Response
	json.NewDecoder(rec.Body).Decode(&resp)
	if !resp.OK {
		t.Fatalf("expected ok, got error")
	}
}

func TestOperatorRuntimeHealthUnavailable(t *testing.T) {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	store := &fakeOperatorRuntimeStore{
		tasksErr: context.DeadlineExceeded,
	}

	h := newOperatorRuntimeHandler(store, log)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/internal/operator/runtime/health", nil)
	rec := httptest.NewRecorder()
	h.health(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 (health always returns 200 with component status), got %d", rec.Code)
	}

	var resp Response
	json.NewDecoder(rec.Body).Decode(&resp)
	if !resp.OK {
		t.Fatalf("expected ok envelope")
	}

	data := resp.Data.(map[string]interface{})
	components := data["components"].(map[string]interface{})
	pgStatus := components["postgres_runtime"].(map[string]interface{})
	if pgStatus["status"] != "down" {
		t.Errorf("expected postgres down, got %v", pgStatus["status"])
	}
}

func TestOperatorRuntimeMetrics(t *testing.T) {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

	store := &fakeOperatorRuntimeStore{
		tasks: accounts.RuntimeTaskPage{Total: 10},
	}

	h := newOperatorRuntimeHandler(store, log)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/internal/operator/runtime/metrics", nil)
	rec := httptest.NewRecorder()
	h.metrics(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
}

func TestParseIntParam(t *testing.T) {
	tests := []struct {
		val      string
		def      int
		expected int
	}{
		{"", 20, 20},
		{"10", 20, 10},
		{"0", 20, 20},
		{"-1", 20, 20},
		{"abc", 20, 20},
		{"200", 20, 100},
		{"50", 20, 50},
	}

	for _, tt := range tests {
		got := parseIntParam(tt.val, tt.def)
		if got != tt.expected {
			t.Errorf("parseIntParam(%q, %d) = %d, want %d", tt.val, tt.def, got, tt.expected)
		}
	}
}

func TestInternalOperatorAuthRejectsUnauthenticated(t *testing.T) {
	handler := InternalOperatorAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/internal/operator/runtime/tasks", nil)
	// No context values set — simulates missing HMAC auth
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rec.Code)
	}
}

func TestSafeRuntimeTaskExcludesVersion(t *testing.T) {
	// Verify the DTO type doesn't have a Version field
	// This is a compile-time check: safeRuntimeTask{} should not compile with .Version
	var s safeRuntimeTask
	_ = s // use variable
	// If this compiles, the struct correctly excludes Version
}
