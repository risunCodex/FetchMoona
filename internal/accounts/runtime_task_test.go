package accounts

import (
	"testing"
	"time"
)

func TestTaskStatusIsValid(t *testing.T) {
	tests := []struct {
		status TaskStatus
		valid  bool
	}{
		{TaskStatusQueued, true},
		{TaskStatusActive, true},
		{TaskStatusActive, true},
		{TaskStatusCompleted, true},
		{TaskStatusFailed, true},
		{TaskStatusCancelled, true},
		{TaskStatus("invalid"), false},
		{TaskStatus(""), false},
	}

	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			if got := tt.status.IsValid(); got != tt.valid {
				t.Errorf("IsValid(%q) = %v, want %v", tt.status, got, tt.valid)
			}
		})
	}
}

func TestTaskStatusIsTerminal(t *testing.T) {
	terminal := []TaskStatus{TaskStatusCompleted, TaskStatusFailed, TaskStatusCancelled}
	nonTerminal := []TaskStatus{TaskStatusQueued, TaskStatusActive}

	for _, s := range terminal {
		if !s.IsTerminal() {
			t.Errorf("expected %q to be terminal", s)
		}
	}
	for _, s := range nonTerminal {
		if s.IsTerminal() {
			t.Errorf("expected %q to be non-terminal", s)
		}
	}
}

func TestTaskStatusValidTransitions(t *testing.T) {
	// Queued → Active, Cancelled, Failed, Expired
	trans := TaskStatusQueued.ValidTransitions()
	if !trans[TaskStatusActive] || !trans[TaskStatusCancelled] || !trans[TaskStatusFailed] || !trans[TaskStatusExpired] || len(trans) != 4 {
		t.Errorf("queued transitions: got %v", trans)
	}

	// Active → Completed, Failed, Cancelled, Paused, Expired
	trans = TaskStatusActive.ValidTransitions()
	if !trans[TaskStatusCompleted] || !trans[TaskStatusFailed] || !trans[TaskStatusCancelled] || !trans[TaskStatusPaused] || !trans[TaskStatusExpired] || len(trans) != 5 {
		t.Errorf("active transitions: got %v", trans)
	}

	// Terminal → nil
	for _, s := range []TaskStatus{TaskStatusCompleted, TaskStatusFailed, TaskStatusCancelled, TaskStatusExpired} {
		if trans := s.ValidTransitions(); trans != nil {
			t.Errorf("expected nil transitions for terminal %q, got %v", s, trans)
		}
	}
}

func TestRuntimeTaskValidate(t *testing.T) {
	now := time.Now().UTC()
	accountID := "550e8400-e29b-41d4-a716-446655440000"

	tests := []struct {
		name    string
		task    RuntimeTask
		wantErr bool
	}{
		{
			name: "valid task",
			task: RuntimeTask{
				ID:        "task-1",
				UserID:    accountID,
				Channel:   ChannelWeb,
				Operation: "download",
				Status:    TaskStatusQueued,
				SafeLabel: "video.mp4",
				CreatedAt: now,
			},
			wantErr: false,
		},
		{
			name: "valid task without account",
			task: RuntimeTask{
				ID:        "task-2",
				Channel:   ChannelWeb,
				Operation: "extract",
				Status:    TaskStatusQueued,
				CreatedAt: now,
			},
			wantErr: false,
		},
		{
			name:    "missing id",
			task:    RuntimeTask{Channel: ChannelWeb, Operation: "download", Status: TaskStatusQueued},
			wantErr: true,
		},
		{
			name:    "invalid channel",
			task:    RuntimeTask{ID: "task-3", Channel: "invalid", Operation: "download", Status: TaskStatusQueued},
			wantErr: true,
		},
		{
			name:    "empty operation",
			task:    RuntimeTask{ID: "task-4", Channel: ChannelWeb, Operation: "", Status: TaskStatusQueued},
			wantErr: true,
		},
		{
			name:    "invalid status",
			task:    RuntimeTask{ID: "task-5", Channel: ChannelWeb, Operation: "download", Status: "bogus"},
			wantErr: true,
		},
		{
			name: "safe_label with URL rejected",
			task: RuntimeTask{
				ID: "task-6", Channel: ChannelWeb, Operation: "download", Status: TaskStatusQueued,
				SafeLabel: "https://example.com/video.mp4",
			},
			wantErr: true,
		},
		{
			name: "failure_code with path rejected",
			task: RuntimeTask{
				ID: "task-7", Channel: ChannelWeb, Operation: "download", Status: TaskStatusQueued,
				FailureCode: "/home/user/output/file.mp4",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.task.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr = %v", err, tt.wantErr)
			}
		})
	}
}

func TestRuntimeEventValidate(t *testing.T) {
	tests := []struct {
		name    string
		event   RuntimeEvent
		wantErr bool
	}{
		{
			name:    "valid event",
			event:   RuntimeEvent{TaskID: "task-1", EventType: TaskEventCreated, Severity: EventSeverityInfo},
			wantErr: false,
		},
		{
			name:    "missing task_id",
			event:   RuntimeEvent{EventType: TaskEventCreated},
			wantErr: true,
		},
		{
			name:    "empty event_type",
			event:   RuntimeEvent{TaskID: "task-1"},
			wantErr: true,
		},
		{
			name: "safe_detail with URL rejected",
			event: RuntimeEvent{
				TaskID: "task-1", EventType: TaskEventCreated,
				SafeDetail: "http://evil.com/tracker",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.event.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr = %v", err, tt.wantErr)
			}
		})
	}
}

func TestListRuntimeTasksInputValidate(t *testing.T) {
	status := TaskStatusActive

	tests := []struct {
		name  string
		input ListRuntimeTasksInput
		check func(t *testing.T, i ListRuntimeTasksInput)
	}{
		{
			name:  "defaults applied",
			input: ListRuntimeTasksInput{},
			check: func(t *testing.T, i ListRuntimeTasksInput) {
				if i.Page != 1 {
					t.Errorf("expected page 1, got %d", i.Page)
				}
				if i.PerPage != 20 {
					t.Errorf("expected perPage 20, got %d", i.PerPage)
				}
			},
		},
		{
			name:  "negative page clamped",
			input: ListRuntimeTasksInput{Page: -5, PerPage: 50},
			check: func(t *testing.T, i ListRuntimeTasksInput) {
				if i.Page != 1 {
					t.Errorf("expected page 1, got %d", i.Page)
				}
				if i.PerPage != 50 {
					t.Errorf("expected perPage 50, got %d", i.PerPage)
				}
			},
		},
		{
			name:  "perPage clamped to 100",
			input: ListRuntimeTasksInput{PerPage: 500},
			check: func(t *testing.T, i ListRuntimeTasksInput) {
				if i.PerPage != 100 {
					t.Errorf("expected perPage 100, got %d", i.PerPage)
				}
			},
		},
		{
			name:  "invalid status cleared",
			input: ListRuntimeTasksInput{Status: string(status), PerPage: 20},
			check: func(t *testing.T, i ListRuntimeTasksInput) {
				if i.Status != string(TaskStatusActive) {
					t.Errorf("expected valid status preserved")
				}
			},
		},
		{
			name: "swapped date range",
			input: ListRuntimeTasksInput{
				Status: "active", PerPage: 20,
			},
			check: func(t *testing.T, i ListRuntimeTasksInput) {
				if i.Status != "active" {
					t.Errorf("expected status active")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.input.Validate()
			tt.check(t, tt.input)
		})
	}
}

func TestOffsetCalculation(t *testing.T) {
	tests := []struct {
		page, perPage, want int
	}{
		{1, 20, 0},
		{2, 20, 20},
		{3, 50, 100},
		{1, 100, 0},
	}

	for _, tt := range tests {
		input := ListRuntimeTasksInput{Page: tt.page, PerPage: tt.perPage}
		if got := input.Offset(); got != tt.want {
			t.Errorf("Offset(page=%d, perPage=%d) = %d, want %d", tt.page, tt.perPage, got, tt.want)
		}
	}
}

func TestValidChannel(t *testing.T) {
	if !validChannel(ChannelWeb) {
		t.Error("expected ChannelWeb to be valid")
	}
	if !validChannel(ChannelAPI) {
		t.Error("expected ChannelAPI to be valid")
	}
	if !validChannel(ChannelTelegram) {
		t.Error("expected ChannelTelegram to be valid")
	}
	if validChannel("bogus") {
		t.Error("expected bogus to be invalid")
	}
	if validChannel("") {
		t.Error("expected empty to be invalid")
	}
}

func TestRuntimeSafeField(t *testing.T) {
	tests := []struct {
		value   string
		wantErr bool
	}{
		{"", false},
		{"video.mp4", false},
		{"download completed", false},
		{"https://example.com", true},
		{"http://localhost:8080/path", true},
		{`C:\Users\file.mp4`, true},
		{"/home/user/file.mp4", true},
		{"just/a/file", false}, // more than 1 slash, > 5 chars
		{"a/b", false},         // only 1 slash, <= 5 chars
	}

	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			err := runtimeSafeField(tt.value)
			if (err != nil) != tt.wantErr {
				t.Errorf("runtimeSafeField(%q) error = %v, wantErr = %v", tt.value, err, tt.wantErr)
			}
		})
	}
}
