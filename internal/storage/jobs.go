package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	runtime "fetchmoona/internal/runtime"
)

const (
	StatePending     = "pending"
	StateDownloading = "downloading"
	StateMerging     = "merging"
	StateConverting  = "converting"
	StateCompleted   = "completed"
	StateFailed      = "failed"
	StateExpired     = "expired"
	StateCancelled   = "cancelled"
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
	StartedAt       time.Time `json:"started_at,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
	Message         string    `json:"message,omitempty"`
	Progress        int       `json:"progress,omitempty"` // 0-100
	SelectedFormats []string  `json:"selected_formats,omitempty"`
	Artifact        *Artifact `json:"artifact,omitempty"`
	Error           *JobError `json:"error,omitempty"`
	// Orphan detection fields
	ActiveSince   *time.Time `json:"active_since,omitempty"`
	InstanceID    string     `json:"instance_id,omitempty"`
	LastHeartbeat *time.Time `json:"last_heartbeat,omitempty"`
}

type JobMetadata struct {
	SelectedFormats []string
}

type JobManager struct {
	dir          string
	artifacts    *ArtifactStore
	jobTimeout   time.Duration
	instanceID   string
	mu           sync.Mutex
	fileMu       sync.RWMutex
	active       map[string]time.Time
	cancels      map[string]context.CancelFunc
	queue        *JobQueue
	done         chan struct{}
	closeOnce    sync.Once
	shuttingDown atomic.Bool
	dedupMu      sync.Mutex
	dedup        map[string]string
	dedupByJob   map[string]string
}

type JobUpdate struct {
	State    string
	Message  string
	Progress int
}

type JobRunner func(context.Context, func(JobUpdate)) (*Artifact, JobMetadata, *JobError)

func NewJobManager(dir string, artifactStore *ArtifactStore, jobTimeout time.Duration, maxConcurrent int) (*JobManager, error) {
	if strings.TrimSpace(dir) == "" {
		dir = runtime.Subdir("jobs")
	}
	if jobTimeout <= 0 {
		jobTimeout = 30 * time.Minute
	}
	if maxConcurrent <= 0 {
		maxConcurrent = 10
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create job dir: %w", err)
	}
	instanceID, _ := os.Hostname()
	if instanceID == "" {
		instanceID = fmt.Sprintf("instance-%d", time.Now().UnixNano())
	}
	m := &JobManager{
		dir:        dir,
		artifacts:  artifactStore,
		jobTimeout: jobTimeout,
		instanceID: instanceID,
		active:     map[string]time.Time{},
		cancels:    map[string]context.CancelFunc{},
		queue:      NewJobQueue(JobQueueConfig{MaxConcurrent: maxConcurrent}),
		done:       make(chan struct{}),
		dedup:      map[string]string{},
		dedupByJob: map[string]string{},
	}
	go func() {
		t := time.NewTicker(5 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				m.cleanupStuckJobs(30 * time.Minute)
				m.cleanupOldJobFiles(24 * time.Hour)
			case <-m.done:
				return
			}
		}
	}()
	go m.orphanDetector()
	return m, nil
}

// Close stops background goroutines. Safe to call multiple times.
func (m *JobManager) Close() error {
	m.closeOnce.Do(func() { close(m.done) })
	return nil
}

// Shutdown signals the job manager to stop accepting new jobs and waits for
// active jobs to finish. The provided context controls the maximum wait time.
func (m *JobManager) Shutdown(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.shuttingDown.Store(true)
	slog.Info("job_manager_shutdown_started", "active_jobs", m.ActiveCount())
	done := make(chan struct{})
	go func() {
		for {
			if m.ActiveCount() == 0 {
				close(done)
				return
			}
			select {
			case <-ctx.Done():
				close(done)
				return
			case <-time.After(500 * time.Millisecond):
			}
		}
	}()
	<-done
	if ctx.Err() != nil {
		return fmt.Errorf("job manager shutdown: %d jobs still active", m.ActiveCount())
	}
	slog.Info("job_manager_shutdown_complete")
	return nil
}

func (m *JobManager) Create(ctx context.Context, jobType string, priority Priority, runner JobRunner) (*Job, error) {
	if m == nil {
		return nil, fmt.Errorf("job manager is nil")
	}
	if m.shuttingDown.Load() {
		return nil, fmt.Errorf("job manager is shutting down")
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
	m.active[id] = time.Now().UTC()
	m.mu.Unlock()

	if err := m.queue.Submit(ctx, priority); err != nil {
		m.mu.Lock()
		delete(m.active, id)
		m.mu.Unlock()
		return nil, fmt.Errorf("too many concurrent jobs: %w", err)
	}
	go m.run(job, runner)
	return job, nil
}

func (m *JobManager) run(job *Job, runner JobRunner) {
	defer m.queue.Release()
	defer func() {
		m.dedupMu.Lock()
		if key, ok := m.dedupByJob[job.ID]; ok {
			delete(m.dedup, key)
			delete(m.dedupByJob, job.ID)
		}
		m.dedupMu.Unlock()
	}()
	defer func() {
		if recovered := recover(); recovered != nil {
			m.mu.Lock()
			delete(m.active, job.ID)
			delete(m.cancels, job.ID)
			m.mu.Unlock()
			job.State = StateFailed
			job.Error = &JobError{Code: "job_panic", Message: fmt.Sprintf("job panicked: %v", recovered)}
			job.UpdatedAt = time.Now().UTC()
			if err := m.save(job); err != nil {
				slog.Error("job_save_failed", "job_id", job.ID, "state", job.State, "error", err)
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), m.jobTimeout)
	defer cancel()
	m.mu.Lock()
	m.cancels[job.ID] = cancel
	m.mu.Unlock()

	if current, err := m.read(job.ID); err == nil && current.State == StateCancelled {
		m.mu.Lock()
		delete(m.active, job.ID)
		delete(m.cancels, job.ID)
		m.mu.Unlock()
		return
	}
	var jobStateMu sync.Mutex
	mutateAndSave := func(mutator func()) {
		jobStateMu.Lock()
		mutator()
		if err := m.save(job); err != nil {
			slog.Error("job_save_failed", "job_id", job.ID, "state", job.State, "error", err)
		}
		jobStateMu.Unlock()
	}

	update := func(u JobUpdate) {
		if ctx.Err() != nil {
			return
		}
		mutateAndSave(func() {
			if strings.TrimSpace(u.State) != "" {
				job.State = u.State
			}
			if strings.TrimSpace(u.Message) != "" {
				job.Message = u.Message
			}
			if u.Progress >= 0 {
				job.Progress = u.Progress
			}
			job.UpdatedAt = time.Now().UTC()
		})
	}
	job.StartedAt = time.Now().UTC()
	now := time.Now().UTC()
	job.ActiveSince = &now
	job.InstanceID = m.instanceID
	job.LastHeartbeat = &now
	update(JobUpdate{State: stageForType(job.Type)})

	// Heartbeat: update last_heartbeat every 30 s while the job runs.
	hbDone := make(chan struct{})
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				mutateAndSave(func() {
					ts := time.Now().UTC()
					job.LastHeartbeat = &ts
				})
			case <-hbDone:
				return
			case <-m.done:
				return
			}
		}
	}()

	artifact, meta, jobErr := runner(ctx, update)
	close(hbDone)
	m.mu.Lock()
	delete(m.active, job.ID)
	delete(m.cancels, job.ID)
	m.mu.Unlock()
	if ctx.Err() == context.Canceled {
		mutateAndSave(func() {
			job.UpdatedAt = time.Now().UTC()
			job.SelectedFormats = meta.SelectedFormats
			job.State = StateCancelled
			job.Error = &JobError{Code: "job_cancelled", Message: "job was cancelled"}
		})
		return
	}
	if jobErr != nil {
		mutateAndSave(func() {
			job.UpdatedAt = time.Now().UTC()
			job.SelectedFormats = meta.SelectedFormats
			job.State = StateFailed
			job.Error = jobErr
		})
		return
	}
	mutateAndSave(func() {
		job.UpdatedAt = time.Now().UTC()
		job.SelectedFormats = meta.SelectedFormats
		job.State = StateCompleted
		job.Artifact = artifact
		job.Error = nil
	})
}

func (m *JobManager) Cancel(ctx context.Context, id string) error {
	if m == nil {
		return fmt.Errorf("job manager is nil")
	}
	id = strings.TrimSpace(id)
	job, err := m.read(id)
	if err != nil {
		return err
	}
	switch job.State {
	case StateCompleted, StateFailed, StateExpired, StateCancelled:
		return nil
	}
	m.mu.Lock()
	cancel := m.cancels[id]
	delete(m.active, id)
	delete(m.cancels, id)
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	job.State = StateCancelled
	job.Message = "Job cancelled"
	job.Error = &JobError{Code: "job_cancelled", Message: "job was cancelled"}
	job.UpdatedAt = time.Now().UTC()
	return m.save(job)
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
			if err := m.save(job); err != nil {
				slog.Error("job_save_failed", "job_id", job.ID, "state", job.State, "error", err)
			}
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

func (m *JobManager) ActiveJobs() []*Job {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	ids := make([]string, 0, len(m.active))
	for id := range m.active {
		ids = append(ids, id)
	}
	m.mu.Unlock()

	var jobs []*Job
	for _, id := range ids {
		if job, err := m.read(id); err == nil {
			jobs = append(jobs, job)
		}
	}
	return jobs
}

func (m *JobManager) FindRunningJob(dedupKey string) (string, bool) {
	if m == nil {
		return "", false
	}
	m.dedupMu.Lock()
	defer m.dedupMu.Unlock()
	jobID, ok := m.dedup[dedupKey]
	if !ok {
		return "", false
	}
	m.mu.Lock()
	_, active := m.active[jobID]
	m.mu.Unlock()
	if !active {
		delete(m.dedup, dedupKey)
		delete(m.dedupByJob, jobID)
		return "", false
	}
	return jobID, true
}

func (m *JobManager) RegisterDedup(dedupKey, jobID string) {
	if m == nil {
		return
	}
	m.dedupMu.Lock()
	defer m.dedupMu.Unlock()
	m.dedup[dedupKey] = jobID
	m.dedupByJob[jobID] = dedupKey
}

func NormalizeURL(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return strings.TrimSpace(rawURL)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	trackingParams := map[string]bool{
		"utm_source": true, "utm_medium": true, "utm_campaign": true,
		"utm_term": true, "utm_content": true, "utm_id": true,
		"fbclid": true, "gclid": true, "dclid": true, "gbraid": true,
		"wbraid": true, "msclkid": true, "twclid": true, "igshid": true,
		"mc_cid": true, "mc_eid": true, "ref": true, "_ga": true,
	}
	q := u.Query()
	changed := false
	for k := range q {
		if trackingParams[k] || strings.HasPrefix(k, "utm_") {
			q.Del(k)
			changed = true
		}
	}
	if changed {
		u.RawQuery = q.Encode()
	} else {
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func (m *JobManager) cleanupStuckJobs(maxDuration time.Duration) {
	m.mu.Lock()
	var stuck []string
	cancelsToCall := make(map[string]context.CancelFunc)
	cutoff := time.Now().UTC().Add(-maxDuration)
	for id, startedAt := range m.active {
		if startedAt.Before(cutoff) {
			stuck = append(stuck, id)
			// Collect cancel functions to call after releasing the lock
			if cancel, ok := m.cancels[id]; ok {
				cancelsToCall[id] = cancel
			}
		}
	}
	for _, id := range stuck {
		delete(m.active, id)
		delete(m.cancels, id)
	}
	m.mu.Unlock()

	// Cancel the worker goroutines outside the lock to avoid deadlocks
	for _, cancel := range cancelsToCall {
		cancel()
	}

	for _, id := range stuck {
		if job, err := m.read(id); err == nil {
			job.State = StateFailed
			job.Error = &JobError{Code: "job_timeout", Message: "job exceeded maximum duration"}
			job.UpdatedAt = time.Now().UTC()
			if err := m.save(job); err != nil {
				slog.Error("job_save_failed", "job_id", job.ID, "state", job.State, "error", err)
			}
		}
	}
}

// cleanupOldJobFiles removes job state files for terminal jobs older than maxAge.
func (m *JobManager) cleanupOldJobFiles(maxAge time.Duration) {
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		return
	}
	cutoff := time.Now().UTC().Add(-maxAge)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		// Skip actively running jobs.
		m.mu.Lock()
		_, isActive := m.active[id]
		m.mu.Unlock()
		if isActive {
			continue
		}
		job, err := m.read(id)
		if err != nil {
			// Unreadable/corrupt file older than maxAge — remove it.
			_ = os.Remove(filepath.Join(m.dir, e.Name()))
			continue
		}
		// Only remove terminal state jobs.
		switch job.State {
		case StateCompleted, StateFailed, StateExpired, StateCancelled:
			_ = os.Remove(filepath.Join(m.dir, e.Name()))
		}
	}
}

// orphanDetector runs every minute and marks running jobs as failed if:
//   - active_since is older than 35 minutes (job started but never finished), AND
//   - last_heartbeat is older than 2 minutes (instance is no longer alive)
//
// This recovers jobs left in a running state after a server crash/restart.
func (m *JobManager) orphanDetector() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			m.detectOrphans()
		case <-m.done:
			return
		}
	}
}

func (m *JobManager) detectOrphans() {
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		slog.Error("orphan_detector_readdir", "error", err)
		return
	}
	now := time.Now().UTC()
	activeSinceCutoff := now.Add(-35 * time.Minute)
	heartbeatCutoff := now.Add(-2 * time.Minute)

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")

		// Skip jobs this instance is actively running.
		m.mu.Lock()
		_, isActive := m.active[id]
		m.mu.Unlock()
		if isActive {
			continue
		}

		job, err := m.read(id)
		if err != nil {
			continue
		}
		// Only inspect jobs stuck in a running-like state.
		switch job.State {
		case StatePending, StateDownloading, StateMerging, StateConverting:
		default:
			continue
		}
		if job.ActiveSince == nil || job.LastHeartbeat == nil {
			continue
		}
		if job.ActiveSince.Before(activeSinceCutoff) && job.LastHeartbeat.Before(heartbeatCutoff) {
			job.State = StateFailed
			job.Error = &JobError{Code: "job_orphaned", Message: "job orphaned: server restarted or crashed"}
			job.UpdatedAt = now
			if err := m.save(job); err != nil {
				slog.Error("orphan_detector_save", "job_id", job.ID, "error", err)
			} else {
				slog.Warn("orphan_job_failed", "job_id", job.ID, "instance_id", job.InstanceID,
					"active_since", job.ActiveSince, "last_heartbeat", job.LastHeartbeat)
			}
		}
	}
}

func (m *JobManager) save(job *Job) error {
	m.fileMu.Lock()
	defer m.fileMu.Unlock()
	path := filepath.Join(m.dir, job.ID+".json")
	if err := writeJSONFile(path, job); err != nil {
		return fmt.Errorf("encode job: %w", err)
	}
	return nil
}

func (m *JobManager) read(id string) (*Job, error) {
	m.fileMu.RLock()
	defer m.fileMu.RUnlock()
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

func writeJSONFile(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

func randomHexID(prefix string) (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate id: %w", err)
	}
	if prefix == "" {
		return hex.EncodeToString(buf), nil
	}
	return prefix + hex.EncodeToString(buf), nil
}
