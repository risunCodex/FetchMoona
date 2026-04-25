package storage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestManagerCompletesJobAndPersistsArtifact(t *testing.T) {
	store, err := NewArtifactStore(filepath.Join(t.TempDir(), "artifacts"), time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := NewJobManager(filepath.Join(t.TempDir(), "jobs"), store, 30*time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	job, err := manager.Create("download", func(context.Context, func(JobUpdate)) (*Artifact, JobMetadata, *JobError) {
		path := filepath.Join(t.TempDir(), "result.bin")
		if err := os.WriteFile(path, []byte("demo"), 0o644); err != nil {
			t.Fatal(err)
		}
		artifact, err := store.SaveFile(path, "result.bin", "application/octet-stream", 4)
		if err != nil {
			t.Fatal(err)
		}
		return artifact, JobMetadata{SelectedFormats: []string{"18"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		stored, err := manager.Get(job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.State == StateCompleted {
			if stored.Artifact == nil || stored.Artifact.ID == "" {
				t.Fatal("expected artifact metadata")
			}
			if len(stored.SelectedFormats) != 1 || stored.SelectedFormats[0] != "18" {
				t.Fatalf("selected formats = %#v", stored.SelectedFormats)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("job did not complete")
}

func TestManagerTracksActiveJobs(t *testing.T) {
	store, err := NewArtifactStore(filepath.Join(t.TempDir(), "artifacts"), time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := NewJobManager(filepath.Join(t.TempDir(), "jobs"), store, 30*time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	finish := make(chan struct{})
	_, err = manager.Create("merge", func(context.Context, func(JobUpdate)) (*Artifact, JobMetadata, *JobError) {
		close(started)
		<-finish
		return nil, JobMetadata{}, &JobError{Code: "failed", Message: "failed"}
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if manager.ActiveCount() != 1 {
		t.Fatalf("active jobs = %d, want 1", manager.ActiveCount())
	}
	close(finish)
	time.Sleep(20 * time.Millisecond)
	if manager.ActiveCount() != 0 {
		t.Fatalf("active jobs = %d, want 0", manager.ActiveCount())
	}
}

func TestCleanupStuckJobs(t *testing.T) {
	store, err := NewArtifactStore(filepath.Join(t.TempDir(), "artifacts"), time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := NewJobManager(filepath.Join(t.TempDir(), "jobs"), store, 30*time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}

	// Create a job that blocks forever
	started := make(chan struct{})
	job, err := manager.Create("download", func(context.Context, func(JobUpdate)) (*Artifact, JobMetadata, *JobError) {
		close(started)
		select {} // block forever
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started

	// Backdate the startedAt in active map to simulate a stuck job
	manager.mu.Lock()
	manager.active[job.ID] = time.Now().UTC().Add(-31 * time.Minute)
	manager.mu.Unlock()

	manager.cleanupStuckJobs(30 * time.Minute)

	if manager.ActiveCount() != 0 {
		t.Fatalf("active jobs = %d, want 0 after cleanup", manager.ActiveCount())
	}
	stored, err := manager.read(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != StateFailed {
		t.Fatalf("state = %q, want %q", stored.State, StateFailed)
	}
	if stored.Error == nil || stored.Error.Code != "job_timeout" {
		t.Fatalf("error = %#v, want job_timeout", stored.Error)
	}
}

func TestManagerMarksPanicAsFailed(t *testing.T) {
	store, err := NewArtifactStore(filepath.Join(t.TempDir(), "artifacts"), time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := NewJobManager(filepath.Join(t.TempDir(), "jobs"), store, 30*time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	job, err := manager.Create("merge", func(context.Context, func(JobUpdate)) (*Artifact, JobMetadata, *JobError) {
		panic("boom")
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		stored, err := manager.Get(job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.State == StateFailed {
			if stored.Error == nil || stored.Error.Code != "job_panic" {
				t.Fatalf("panic job error = %#v", stored.Error)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("panic job did not fail in time")
}
