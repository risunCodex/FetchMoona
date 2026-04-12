package web

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"fetchmoona/internal/api"
	"fetchmoona/internal/runtimepaths"
)

type statsEvent string

const (
	statsEventVisit      statsEvent = "visit"
	statsEventExtraction statsEvent = "extraction"
	statsEventDownload   statsEvent = "download"
)

type statsStore struct {
	mu            sync.Mutex
	currentDate   string
	updatedAt     time.Time
	visitorsTotal int64
	visitorsToday int64
	extractTotal  int64
	extractToday  int64
	downloadTotal int64
	downloadToday int64
	filePath      string
}

type statsResponse struct {
	Visitors struct {
		Today int64 `json:"today"`
		Total int64 `json:"total"`
	} `json:"visitors"`
	Extractions struct {
		Today int64 `json:"today"`
		Total int64 `json:"total"`
	} `json:"extractions"`
	Downloads struct {
		Today int64 `json:"today"`
		Total int64 `json:"total"`
	} `json:"downloads"`
	UpdatedAt string `json:"updated_at"`
}

type statsLogRequest struct {
	Event  string `json:"event"`
	Amount int64  `json:"amount"`
}

var stats = newStatsStore()

func newStatsStore() *statsStore {
	root, err := runtimepaths.EnsureSubdir("stats")
	filePath := ""
	if err == nil {
		filePath = filepath.Join(root, "stats.json")
	}
	store := &statsStore{currentDate: time.Now().Format("2006-01-02"), filePath: filePath}
	store.loadFromFile()
	return store
}

func (s *statsStore) ensureDateLocked(now time.Time) {
	date := now.Format("2006-01-02")
	if s.currentDate == date {
		return
	}
	s.currentDate = date
	s.visitorsToday = 0
	s.extractToday = 0
	s.downloadToday = 0
}

func (s *statsStore) record(event statsEvent, amount int64) {
	if amount <= 0 {
		amount = 1
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDateLocked(now)
	s.updatedAt = now
	switch event {
	case statsEventVisit:
		s.visitorsToday += amount
		s.visitorsTotal += amount
	case statsEventExtraction:
		s.extractToday += amount
		s.extractTotal += amount
	case statsEventDownload:
		s.downloadToday += amount
		s.downloadTotal += amount
	}
	s.persistLocked()
}

func (s *statsStore) snapshot() statsResponse {
	now := time.Now()
	s.mu.Lock()
	s.ensureDateLocked(now)
	if s.updatedAt.IsZero() {
		s.updatedAt = now
	}
	resp := statsResponse{
		UpdatedAt: s.updatedAt.Format(time.RFC3339),
	}
	resp.Visitors.Today = s.visitorsToday
	resp.Visitors.Total = s.visitorsTotal
	resp.Extractions.Today = s.extractToday
	resp.Extractions.Total = s.extractTotal
	resp.Downloads.Today = s.downloadToday
	resp.Downloads.Total = s.downloadTotal
	s.mu.Unlock()
	return resp
}

func (s *statsStore) loadFromFile() {
	if s.filePath == "" {
		return
	}
	data, err := os.ReadFile(s.filePath)
	if err != nil {
		return
	}
	var stored struct {
		CurrentDate   string `json:"current_date"`
		UpdatedAt     string `json:"updated_at"`
		VisitorsTotal int64  `json:"visitors_total"`
		VisitorsToday int64  `json:"visitors_today"`
		ExtractTotal  int64  `json:"extract_total"`
		ExtractToday  int64  `json:"extract_today"`
		DownloadTotal int64  `json:"download_total"`
		DownloadToday int64  `json:"download_today"`
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return
	}
	s.currentDate = stored.CurrentDate
	if parsed, err := time.Parse(time.RFC3339, stored.UpdatedAt); err == nil {
		s.updatedAt = parsed
	}
	s.visitorsTotal = stored.VisitorsTotal
	s.visitorsToday = stored.VisitorsToday
	s.extractTotal = stored.ExtractTotal
	s.extractToday = stored.ExtractToday
	s.downloadTotal = stored.DownloadTotal
	s.downloadToday = stored.DownloadToday
}

func (s *statsStore) persistLocked() {
	if s.filePath == "" {
		return
	}
	payload := struct {
		CurrentDate   string `json:"current_date"`
		UpdatedAt     string `json:"updated_at"`
		VisitorsTotal int64  `json:"visitors_total"`
		VisitorsToday int64  `json:"visitors_today"`
		ExtractTotal  int64  `json:"extract_total"`
		ExtractToday  int64  `json:"extract_today"`
		DownloadTotal int64  `json:"download_total"`
		DownloadToday int64  `json:"download_today"`
	}{
		CurrentDate:   s.currentDate,
		UpdatedAt:     s.updatedAt.Format(time.RFC3339),
		VisitorsTotal: s.visitorsTotal,
		VisitorsToday: s.visitorsToday,
		ExtractTotal:  s.extractTotal,
		ExtractToday:  s.extractToday,
		DownloadTotal: s.downloadTotal,
		DownloadToday: s.downloadToday,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(s.filePath, data, 0o644)
}

func (r *Router) handleStats(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodGet {
		api.WriteError(w, http.StatusMethodNotAllowed, "method not allowed", time.Now())
		return
	}
	start := time.Now()
	api.WriteSuccess(w, stats.snapshot(), start)
}

func (r *Router) handleStatsLog(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		api.WriteError(w, http.StatusMethodNotAllowed, "method not allowed", time.Now())
		return
	}
	start := time.Now()
	var body statsLogRequest
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		api.WriteError(w, http.StatusBadRequest, "invalid request body", start)
		return
	}
	amount := body.Amount
	if amount <= 0 {
		amount = 1
	}
	switch statsEvent(body.Event) {
	case statsEventVisit, statsEventExtraction, statsEventDownload:
		stats.record(statsEvent(body.Event), amount)
		api.WriteSuccess(w, map[string]any{"ok": true}, start)
		return
	default:
		api.WriteError(w, http.StatusBadRequest, "unsupported stats event", start)
		return
	}
}
