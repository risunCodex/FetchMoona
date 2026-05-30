package api

import (
	"net/http"
	"runtime"
	"time"
)

// healthHandler reports server status, version, uptime, and memory usage.
type healthHandler struct {
	version   string
	startTime time.Time
}

func newHealthHandler(version string) *healthHandler {
	return &healthHandler{version: version, startTime: time.Now()}
}

// HealthData is the payload returned by GET /health.
type HealthData struct {
	Status     string  `json:"status"`
	Version    string  `json:"version"`
	UptimeSecs float64 `json:"uptime_secs"`
	MemAllocMB float64 `json:"mem_alloc_mb"`
	Goroutines int     `json:"goroutines"`
}

func (h *healthHandler) handle(w http.ResponseWriter, r *http.Request) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	data := HealthData{
		Status:     "running",
		Version:    h.version,
		UptimeSecs: time.Since(h.startTime).Seconds(),
		MemAllocMB: float64(m.Alloc) / (1024 * 1024),
		Goroutines: runtime.NumGoroutine(),
	}
	WriteSuccess(w, data, 0)
}
