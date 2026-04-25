package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestJobManagerCompletesAndStoresError(t *testing.T) {
	artifacts, err := NewArtifactStore(filepath.Join(t.TempDir(), "artifacts"), time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	manager, err := NewJobManager(filepath.Join(t.TempDir(), "jobs"), artifacts, time.Minute, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	job, err := manager.Create("download", func(ctx context.Context, update func(JobUpdate)) (*Artifact, JobMetadata, *JobError) {
		return nil, JobMetadata{SelectedFormats: []string{"720p"}}, &JobError{Code: "boom", Message: "failed"}
	})
	if err != nil {
		t.Fatal(err)
	}
	got := waitJob(t, manager, job.ID)
	if got.State != StateFailed || got.Error == nil || got.Error.Code != "boom" {
		t.Fatalf("job = %#v", got)
	}
}

func waitJob(t *testing.T, manager *JobManager, id string) *Job {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		job, err := manager.Get(id)
		if err == nil && (job.State == StateCompleted || job.State == StateFailed) {
			return job
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %s did not finish", id)
	return nil
}
