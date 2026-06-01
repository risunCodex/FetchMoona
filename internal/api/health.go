package api

import (
	_ "embed"
	"net/http"
	"runtime"
	"strings"
	"time"

	"fetchmoona/internal/download"
)

//go:embed health_dashboard.html
var healthDashboardHTML []byte

// healthHandler reports server status, version, uptime, and memory usage.
type healthHandler struct {
	version   string
	startTime time.Time
	engine    *download.Engine
}

func newHealthHandler(version string, engine *download.Engine) *healthHandler {
	return &healthHandler{version: version, startTime: time.Now(), engine: engine}
}

// HealthData is the payload returned by GET /health.
type HealthData struct {
	Status     string                 `json:"status"`
	Version    string                 `json:"version"`
	UptimeSecs float64                `json:"uptime_secs"`
	MemAllocMB float64                `json:"mem_alloc_mb"`
	MemSysMB   float64                `json:"mem_sys_mb"`
	GCCycles   uint32                 `json:"gc_cycles"`
	Goroutines int                    `json:"goroutines"`
	GoMaxProcs int                    `json:"gomaxprocs"`
	NumCPU     int                    `json:"num_cpu"`
	Extractors int                    `json:"extractors"`
	Downloads  download.DownloadStats `json:"downloads"`
}

func (h *healthHandler) handle(w http.ResponseWriter, r *http.Request) {
	// Serve HTML dashboard if browser requests HTML.
	accept := r.Header.Get("Accept")
	if strings.Contains(accept, "text/html") && !strings.Contains(accept, "application/json") {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(healthDashboardHTML)
		return
	}

	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	data := HealthData{
		Status:     "running",
		Version:    h.version,
		UptimeSecs: time.Since(h.startTime).Seconds(),
		MemAllocMB: float64(m.Alloc) / (1024 * 1024),
		MemSysMB:   float64(m.Sys) / (1024 * 1024),
		GCCycles:   m.NumGC,
		Goroutines: runtime.NumGoroutine(),
		GoMaxProcs: runtime.GOMAXPROCS(0),
		NumCPU:     runtime.NumCPU(),
		Extractors: 8,
		Downloads:  h.engine.Stats(),
	}
	WriteSuccess(w, data, 0)
}
