package download

import (
	"context"
	"testing"
	"time"

	"fetchmoona/internal/accounts"
)

func TestRuntimeTaskProjectionRegister(t *testing.T) {
	tracker := NewTracker()
	store := &fakeRuntimeTaskStore{}
	accountID := "550e8400-e29b-41d4-a716-446655440000"

	proj := NewRuntimeTaskProjection(tracker, store, accounts.ChannelWeb, &accountID)

	task := Task{
		ID:        "task-1",
		Status:    StatusQueued,
		CreatedAt: time.Now().UTC(),
	}
	proj.Register(task)

	// Verify in-memory tracker has the task
	stored, ok := proj.GetTask("task-1")
	if !ok {
		t.Fatal("task not found in tracker")
	}
	if stored.ID != "task-1" {
		t.Errorf("expected task-1, got %s", stored.ID)
	}

	// Verify projection store received the started event
	if len(store.started) != 1 {
		t.Fatalf("expected 1 started event, got %d", len(store.started))
	}
	rt := store.started[0]
	if rt.ID != "task-1" {
		t.Errorf("expected task-1, got %s", rt.ID)
	}
	if rt.Channel != accounts.ChannelWeb {
		t.Errorf("expected web channel, got %s", rt.Channel)
	}
	if rt.AccountID == nil || *rt.AccountID != accountID {
		t.Errorf("expected account ID %s, got %v", accountID, rt.AccountID)
	}
	if rt.Status != accounts.TaskStatusQueued {
		t.Errorf("expected queued, got %s", rt.Status)
	}
}

func TestRuntimeTaskProjectionComplete(t *testing.T) {
	tracker := NewTracker()
	store := &fakeRuntimeTaskStore{}

	proj := NewRuntimeTaskProjection(tracker, store, accounts.ChannelWeb, nil)

	// Register then complete
	task := Task{
		ID:        "task-2",
		Status:    StatusQueued,
		CreatedAt: time.Now().UTC(),
	}
	proj.Register(task)
	// Set to downloading then complete
	proj.SetStatus("task-2", StatusDownloading)
	proj.Complete("task-2", "/tmp/output.mp4")

	// Verify completed in tracker
	stored, ok := proj.GetTask("task-2")
	if !ok {
		t.Fatal("task not found")
	}
	if stored.Status != StatusCompleted {
		t.Errorf("expected completed, got %s", stored.Status)
	}

	// Verify projection store received completed event
	if len(store.completed) != 1 {
		t.Fatalf("expected 1 completed event, got %d", len(store.completed))
	}
	if store.completed[0].Status != accounts.TaskStatusCompleted {
		t.Errorf("expected completed status, got %s", store.completed[0].Status)
	}
	// Output path must not leak into safe label
	if store.completed[0].SafeLabel != "output.mp4" {
		t.Errorf("expected only filename 'output.mp4', got %q", store.completed[0].SafeLabel)
	}
}

func TestRuntimeTaskProjectionFail(t *testing.T) {
	tracker := NewTracker()
	store := &fakeRuntimeTaskStore{}

	proj := NewRuntimeTaskProjection(tracker, store, accounts.ChannelAPI, nil)

	task := Task{
		ID:        "task-3",
		Status:    StatusQueued,
		CreatedAt: time.Now().UTC(),
	}
	proj.Register(task)
	proj.SetStatus("task-3", StatusDownloading)
	proj.Fail("task-3", "connection refused: https://cdn.example.com/video.mp4")

	// Verify failed in tracker
	stored, ok := proj.GetTask("task-3")
	if !ok {
		t.Fatal("task not found")
	}
	if stored.Status != StatusFailed {
		t.Errorf("expected failed, got %s", stored.Status)
	}

	// Verify projection store got failed event with safe failure code
	if len(store.completed) != 1 {
		t.Fatalf("expected 1 completed (failed) event, got %d", len(store.completed))
	}
	rt := store.completed[0]
	if rt.Status != accounts.TaskStatusFailed {
		t.Errorf("expected failed, got %s", rt.Status)
	}
	if rt.FailureCode == "" {
		t.Error("expected failure code")
	}
}

func TestRuntimeTaskProjectionCancel(t *testing.T) {
	tracker := NewTracker()
	store := &fakeRuntimeTaskStore{}

	proj := NewRuntimeTaskProjection(tracker, store, accounts.ChannelWeb, nil)

	task := Task{
		ID:        "task-4",
		Status:    StatusQueued,
		CreatedAt: time.Now().UTC(),
	}
	proj.Register(task)
	err := proj.Cancel("task-4")
	if err != nil {
		t.Fatalf("unexpected cancel error: %v", err)
	}

	stored, ok := proj.GetTask("task-4")
	if !ok {
		t.Fatal("task not found")
	}
	if stored.Status != StatusCancelled {
		t.Errorf("expected cancelled, got %s", stored.Status)
	}
}

func TestRuntimeTaskProjectionNilStoreTolerated(t *testing.T) {
	tracker := NewTracker()
	// nil store — projection should not panic
	proj := NewRuntimeTaskProjection(tracker, nil, accounts.ChannelWeb, nil)

	task := Task{
		ID:        "task-5",
		Status:    StatusQueued,
		CreatedAt: time.Now().UTC(),
	}
	proj.Register(task)
	proj.SetStatus("task-5", StatusDownloading)
	proj.Complete("task-5", "/tmp/file.mp4")

	stored, ok := proj.GetTask("task-5")
	if !ok {
		t.Fatal("task not found in tracker")
	}
	if stored.Status != StatusCompleted {
		t.Errorf("expected completed in tracker, got %s", stored.Status)
	}
}

func TestSafeFilenameLabel(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"", ""},
		{"/tmp/output.mp4", "output.mp4"},
		{`C:\Users\data\video.mp4`, "video.mp4"},
		{"simple.txt", "simple.txt"},
		{"/a/b/c/d/file.mkv", "file.mkv"},
		{"noextension", "noextension"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := safeFilenameLabel(tt.input)
			if got != tt.expected {
				t.Errorf("safeFilenameLabel(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

func TestMapDownloadStatus(t *testing.T) {
	tests := []struct {
		download Status
		runtime  accounts.TaskStatus
	}{
		{StatusQueued, accounts.TaskStatusQueued},
		{StatusDownloading, accounts.TaskStatusRunning},
		{StatusAssembling, accounts.TaskStatusAssembling},
		{StatusCompleted, accounts.TaskStatusCompleted},
		{StatusFailed, accounts.TaskStatusFailed},
		{StatusCancelled, accounts.TaskStatusCancelled},
		{Status("bogus"), ""},
	}

	for _, tt := range tests {
		t.Run(string(tt.download), func(t *testing.T) {
			got := mapDownloadStatus(tt.download)
			if got != tt.runtime {
				t.Errorf("mapDownloadStatus(%q) = %q, want %q", tt.download, got, tt.runtime)
			}
		})
	}
}

func TestSafeFailureCode(t *testing.T) {
	tests := []struct {
		input    string
		contains string
		exclude  string
	}{
		{"connection refused", "connection refused", ""},
		{"error: https://evil.com/path", "error: ", "https://"},
	}

	for _, tt := range tests {
		got := safeFailureCode(tt.input)
		if tt.contains != "" && !containsStr(got, tt.contains) {
			t.Errorf("expected %q in %q", tt.contains, got)
		}
		if tt.exclude != "" && containsStr(got, tt.exclude) {
			t.Errorf("expected %q NOT in %q", tt.exclude, got)
		}
	}
}

func containsStr(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// fakeRuntimeTaskStore implements accounts.RuntimeTaskStore for testing.
type fakeRuntimeTaskStore struct {
	started   []accounts.RuntimeTask
	transitions []struct {
		task     accounts.RuntimeTask
		previous accounts.TaskStatus
	}
	completed []accounts.RuntimeTask
}

func (s *fakeRuntimeTaskStore) Started(_ context.Context, task accounts.RuntimeTask) error {
	s.started = append(s.started, task)
	return nil
}

func (s *fakeRuntimeTaskStore) Transitioned(_ context.Context, task accounts.RuntimeTask, previous accounts.TaskStatus) error {
	s.transitions = append(s.transitions, struct {
		task     accounts.RuntimeTask
		previous accounts.TaskStatus
	}{task, previous})
	return nil
}

func (s *fakeRuntimeTaskStore) Completed(_ context.Context, task accounts.RuntimeTask) error {
	s.completed = append(s.completed, task)
	return nil
}

func (s *fakeRuntimeTaskStore) ListTasks(_ context.Context, _ accounts.ListRuntimeTasksInput) (accounts.RuntimeTaskPage, error) {
	return accounts.RuntimeTaskPage{}, nil
}

func (s *fakeRuntimeTaskStore) ListEvents(_ context.Context, _ accounts.ListRuntimeEventsInput) (accounts.RuntimeEventPage, error) {
	return accounts.RuntimeEventPage{}, nil
}

func (s *fakeRuntimeTaskStore) CleanupRetained(_ context.Context, _ time.Time) (int64, error) {
	return 0, nil
}
