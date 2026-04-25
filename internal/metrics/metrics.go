package metrics

import (
	"sync"
	"time"
)

// Metrics provides observability for extraction and download operations.
type Metrics interface {
	RecordExtraction(platform string, success bool, duration time.Duration)
	RecordDownload(success bool, duration time.Duration)
	RecordJobStart()
	RecordJobEnd()
	GetStats() Stats
}

// Stats holds current metric values.
type Stats struct {
	Extractions map[string]ExtractionStats `json:"extractions"`
	Downloads   DownloadStats              `json:"downloads"`
	Jobs        JobStats                   `json:"jobs"`
}

type ExtractionStats struct {
	Total   int64   `json:"total"`
	Success int64   `json:"success"`
	Failure int64   `json:"failure"`
	AvgMs   float64 `json:"avg_duration_ms"`
}

type DownloadStats struct {
	Total   int64   `json:"total"`
	Success int64   `json:"success"`
	Failure int64   `json:"failure"`
	AvgMs   float64 `json:"avg_duration_ms"`
}

type JobStats struct {
	Active int64 `json:"active"`
	Total  int64 `json:"total"`
}

type inMemoryMetrics struct {
	mu          sync.RWMutex
	extractions map[string]*extractionMetric
	downloads   *downloadMetric
	jobs        *jobMetric
}

type extractionMetric struct {
	total      int64
	success    int64
	failure    int64
	totalMs    int64
	sampleSize int64
}

type downloadMetric struct {
	total      int64
	success    int64
	failure    int64
	totalMs    int64
	sampleSize int64
}

type jobMetric struct {
	active int64
	total  int64
}

// NewInMemoryMetrics creates a new in-memory metrics collector.
func NewInMemoryMetrics() Metrics {
	return &inMemoryMetrics{
		extractions: make(map[string]*extractionMetric),
		downloads:   &downloadMetric{},
		jobs:        &jobMetric{},
	}
}

func (m *inMemoryMetrics) RecordExtraction(platform string, success bool, duration time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	
	if m.extractions[platform] == nil {
		m.extractions[platform] = &extractionMetric{}
	}
	
	metric := m.extractions[platform]
	metric.total++
	if success {
		metric.success++
	} else {
		metric.failure++
	}
	
	ms := duration.Milliseconds()
	metric.totalMs += ms
	metric.sampleSize++
}

func (m *inMemoryMetrics) RecordDownload(success bool, duration time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	
	m.downloads.total++
	if success {
		m.downloads.success++
	} else {
		m.downloads.failure++
	}
	
	ms := duration.Milliseconds()
	m.downloads.totalMs += ms
	m.downloads.sampleSize++
}

func (m *inMemoryMetrics) RecordJobStart() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.jobs.active++
	m.jobs.total++
}

func (m *inMemoryMetrics) RecordJobEnd() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.jobs.active > 0 {
		m.jobs.active--
	}
}

func (m *inMemoryMetrics) GetStats() Stats {
	m.mu.RLock()
	defer m.mu.RUnlock()
	
	extractions := make(map[string]ExtractionStats)
	for platform, metric := range m.extractions {
		avgMs := float64(0)
		if metric.sampleSize > 0 {
			avgMs = float64(metric.totalMs) / float64(metric.sampleSize)
		}
		extractions[platform] = ExtractionStats{
			Total:   metric.total,
			Success: metric.success,
			Failure: metric.failure,
			AvgMs:   avgMs,
		}
	}
	
	downloadAvgMs := float64(0)
	if m.downloads.sampleSize > 0 {
		downloadAvgMs = float64(m.downloads.totalMs) / float64(m.downloads.sampleSize)
	}
	
	return Stats{
		Extractions: extractions,
		Downloads: DownloadStats{
			Total:   m.downloads.total,
			Success: m.downloads.success,
			Failure: m.downloads.failure,
			AvgMs:   downloadAvgMs,
		},
		Jobs: JobStats{
			Active: m.jobs.active,
			Total:  m.jobs.total,
		},
	}
}
