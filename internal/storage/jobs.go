package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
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
	SelectedFormats []string  `json:"selected_formats,omitempty"`
	Artifact        *Artifact `json:"artifact,omitempty"`
	Error           *JobError `json:"error,omitempty"`
}

type JobMetadata struct {
	SelectedFormats []string
}

type JobManager struct {
	dir       string
	artifacts *ArtifactStore
	mu        sync.Mutex
	active    map[string]struct{}
}

type JobRunner func(context.Context, func(string)) (*Artifact, JobMetadata, *JobError)

func NewJobManager(dir string, artifactStore *ArtifactStore) (*JobManager, error) {
	if strings.TrimSpace(dir) == "" {
		dir = runtimepaths.Subdir("jobs")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create job dir: %w", err)
	}
	return &JobManager{dir: dir, artifacts: artifactStore, active: map[string]struct{}{}}, nil
}

func (m *JobManager) Create(jobType string, runner JobRunner) (*Job, error) {
	if m == nil {
		return nil, fmt.Errorf("job manager is nil")
	}
	id, err := randomJobID()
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
	update := func(state string) {
		job.State = state
		job.UpdatedAt = time.Now().UTC()
		_ = m.save(job)
	}
	update(stageForType(job.Type))
	artifact, meta, jobErr := runner(context.Background(), update)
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
	data, err := json.MarshalIndent(job, "", "  ")
	if err != nil {
		return fmt.Errorf("encode job: %w", err)
	}
	path := filepath.Join(m.dir, job.ID+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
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

func randomJobID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate job id: %w", err)
	}
	return "job_" + hex.EncodeToString(buf), nil
}
