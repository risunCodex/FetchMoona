package metrics

import (
	"testing"
	"time"
)

func TestInMemoryMetrics(t *testing.T) {
	m := NewInMemoryMetrics()
	
	// Record extractions
	m.RecordExtraction("twitter", true, 100*time.Millisecond)
	m.RecordExtraction("twitter", false, 200*time.Millisecond)
	m.RecordExtraction("instagram", true, 150*time.Millisecond)
	
	// Record downloads
	m.RecordDownload(true, 500*time.Millisecond)
	m.RecordDownload(false, 300*time.Millisecond)
	
	// Record jobs
	m.RecordJobStart()
	m.RecordJobStart()
	m.RecordJobEnd()
	
	stats := m.GetStats()
	
	// Verify extraction stats
	if stats.Extractions["twitter"].Total != 2 {
		t.Errorf("expected twitter total=2, got %d", stats.Extractions["twitter"].Total)
	}
	if stats.Extractions["twitter"].Success != 1 {
		t.Errorf("expected twitter success=1, got %d", stats.Extractions["twitter"].Success)
	}
	if stats.Extractions["twitter"].Failure != 1 {
		t.Errorf("expected twitter failure=1, got %d", stats.Extractions["twitter"].Failure)
	}
	
	// Verify download stats
	if stats.Downloads.Total != 2 {
		t.Errorf("expected downloads total=2, got %d", stats.Downloads.Total)
	}
	if stats.Downloads.Success != 1 {
		t.Errorf("expected downloads success=1, got %d", stats.Downloads.Success)
	}
	
	// Verify job stats
	if stats.Jobs.Active != 1 {
		t.Errorf("expected active jobs=1, got %d", stats.Jobs.Active)
	}
	if stats.Jobs.Total != 2 {
		t.Errorf("expected total jobs=2, got %d", stats.Jobs.Total)
	}
}
