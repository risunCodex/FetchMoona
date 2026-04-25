package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/runtimepaths"
)

const (
	StatePending     = "pending"
	StateDownloading = "downloading"
	StateMerging     = "merging"
	StateConverting  = "converting"
	StateCompleted   = "completed"
	StateFailed      = "failed"
	StateExpired     = "expired"
)

type JobError struct {
	Code      string `json:"code,omitempty"`
	Message   string `json:"message,omitempty"`
	Retryable bool   `json:"retryable,omitempty"`
}

type Job struct {
	ID              string    `json:"id"`
	Type            string    `json:"type"`
	State           string    `json:"state"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	Message         string    `json:"message,omitempty"`
	SelectedFormats []string  `json:"selected_formats,omitempty"`
	Artifact        *Artifact `json:"artifact,omitempty"`
	Error           *JobError `json:"error,omitempty"`
}

type JobMetadata struct {
	SelectedFormats []string
}

type JobManager struct {
	dir        string
	artifacts  *ArtifactStore
	jobTimeout time.Duration
	mu         sync.Mutex
	active     map[string]struct{}
}

type JobUpdate struct {
	State   string
	Message string
}

type JobRunner func(context.Context, func(JobUpdate)) (*Artifact, JobMetadata, *JobError)

func NewJobManager(dir string, artifactStore *ArtifactStore, jobTimeout time.Duration) (*JobManager, error) {
	if strings.TrimSpace(dir) == "" {
		dir = runtimepaths.Subdir("jobs")
	}
	if jobTimeout <= 0 {
		jobTimeout = 30 * time.Minute
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create job dir: %w", err)
	}
	return &JobManager{
		dir:        dir,
		artifacts:  artifactStore,
		jobTimeout: jobTimeout,
		active:     map[string]struct{}{},
	}, nil
}

func (m *JobManager) Create(jobType string, runner JobRunner) (*Job, error) {
	if m == nil {
		return nil, fmt.Errorf("job manager is nil")
	}
	id, err := randomHexID("job_")
	if err != nil {
		return nil, err
	}
	job := &Job{ID: id, Type: strings.TrimSpace(jobType), State: StatePending, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := m.save(job); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.active[id] = struct{}{}
	m.mu.Unlock()
	go m.run(job, runner)
	return job, nil
}

func (m *JobManager) run(job *Job, runner JobRunner) {
	defer func() {
		if recovered := recover(); recovered != nil {
			m.mu.Lock()
			delete(m.active, job.ID)
			m.mu.Unlock()
			job.State = StateFailed
			job.Error = &JobError{Code: "job_panic", Message: fmt.Sprintf("job panicked: %v", recovered)}
			job.UpdatedAt = time.Now().UTC()
			_ = m.save(job)
		}
	}()
	update := func(u JobUpdate) {
		if strings.TrimSpace(u.State) != "" {
			job.State = u.State
		}
		if strings.TrimSpace(u.Message) != "" {
			job.Message = u.Message
		}
		job.UpdatedAt = time.Now().UTC()
		_ = m.save(job)
	}
	update(JobUpdate{State: stageForType(job.Type)})
	ctx, cancel := context.WithTimeout(context.Background(), m.jobTimeout)
	defer cancel()
	artifact, meta, jobErr := runner(ctx, update)
	m.mu.Lock()
	delete(m.active, job.ID)
	m.mu.Unlock()
	job.UpdatedAt = time.Now().UTC()
	job.SelectedFormats = meta.SelectedFormats
	if jobErr != nil {
		job.State = StateFailed
		job.Error = jobErr
		_ = m.save(job)
		return
	}
	job.State = StateCompleted
	job.Artifact = artifact
	job.Error = nil
	_ = m.save(job)
}

func (m *JobManager) Get(id string) (*Job, error) {
	if m == nil {
		return nil, fmt.Errorf("job manager is nil")
	}
	job, err := m.read(strings.TrimSpace(id))
	if err != nil {
		return nil, err
	}
	if job.Artifact != nil && m.artifacts != nil {
		artifact, err := m.artifacts.Get(job.Artifact.ID)
		if err != nil {
			job.State = StateExpired
			job.Artifact = nil
			job.UpdatedAt = time.Now().UTC()
			_ = m.save(job)
		} else {
			job.Artifact = artifact
		}
	}
	return job, nil
}

func (m *JobManager) Artifact(id string) (*Job, *Artifact, error) {
	job, err := m.Get(id)
	if err != nil {
		return nil, nil, err
	}
	if job.Artifact == nil {
		return job, nil, fmt.Errorf("artifact is unavailable")
	}
	return job, job.Artifact, nil
}

func (m *JobManager) ActiveCount() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.active)
}

func (m *JobManager) save(job *Job) error {
	path := filepath.Join(m.dir, job.ID+".json")
	if err := writeJSONFile(path, job); err != nil {
		return fmt.Errorf("encode job: %w", err)
	}
	return nil
}

func (m *JobManager) read(id string) (*Job, error) {
	data, err := os.ReadFile(filepath.Join(m.dir, id+".json"))
	if err != nil {
		return nil, err
	}
	var job Job
	if err := json.Unmarshal(data, &job); err != nil {
		return nil, fmt.Errorf("decode job: %w", err)
	}
	return &job, nil
}

func stageForType(jobType string) string {
	switch strings.ToLower(strings.TrimSpace(jobType)) {
	case "download":
		return StateDownloading
	case "convert":
		return StateConverting
	case "merge":
		return StateMerging
	default:
		return StatePending
	}
}
