package api

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"sync/atomic"
	"time"

	"fetchmoona/internal/download"
)

// ComponentStatus is the safe readiness check result for one dependency.
// It deliberately excludes secrets, DSNs, hostnames, raw errors, and stack
// traces. Consumers render it as structured JSON for operator dashboards or
// simple status probes.
type ComponentStatus struct {
	Status string `json:"status"` // "up" or "down"
}

// ReadinessReport is returned by GET /health/ready. Every component that is
// required for the configured runtime mode must report "up" for the overall
// readiness to pass.
type ReadinessReport struct {
	OK         bool                       `json:"ok"`
	Components map[string]ComponentStatus `json:"components"`
}

// ReadinessDeps holds the external resources that readiness probes. Every
// field is optional; nil means the dependency is not required and the
// component is always reported as "up".
type ReadinessDeps struct {
	// PostgreSQL connection pool. Required when AccountsEnabled is true.
	Postgres *sql.DB

	// Redis client for shared ephemeral state. Required in production.
	// Accepts a simple ping check via Do/Close.
	RedisPinger func(ctx context.Context) error

	// DownloadDir is the configured storage path verified for writability.
	DownloadDir string

	// MinDiskSpaceGB is the minimum free space in GB before reporting down.
	MinDiskSpaceGB int

	// ExtractorCount reports the number of registered extractors. When 0
	// the component is down; the concrete value is populated from the
	// extractor registry at startup.
	ExtractorCount int32

	// BotMode indicates whether the Telegram bot runtime is configured.
	BotMode string

	// BotPostgresReady, BotRedisReady, BotTelegramReachable are set by the
	// Telegram runtime after its own dependency checks pass.
	BotPostgresReady     atomic.Bool
	BotRedisReady        atomic.Bool
	BotTelegramReachable atomic.Bool
}

// healthService holds the handlers for liveness and readiness.
type healthService struct {
	version   string
	startTime time.Time
	engine    *download.Engine
	deps      *ReadinessDeps
	log       *slog.Logger
}

func newHealthService(version string, engine *download.Engine, deps *ReadinessDeps, log *slog.Logger) *healthService {
	return &healthService{
		version:   version,
		startTime: time.Now(),
		engine:    engine,
		deps:      deps,
		log:       log,
	}
}

// ---- Liveness ----

// liveHandler answers GET /health/live. It only checks that the process can
// answer HTTP. No dependency is probed. A 200 means the process is alive;
// operators use readiness for dependency-aware routing decisions.
func (h *healthService) liveHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, `{"ok":true,"status":"alive"}`+"\n")
}

// ---- Readiness ----

func (h *healthService) readyHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()

	report := h.buildReadiness(ctx)
	status := http.StatusOK
	if !report.OK {
		status = http.StatusServiceUnavailable
	}

	WriteJSON(w, status, Response{
		OK:   report.OK,
		Data: report,
	})
}

func (h *healthService) buildReadiness(ctx context.Context) ReadinessReport {
	components := make(map[string]ComponentStatus, 8)

	h.checkPostgres(ctx, components)
	h.checkRedis(ctx, components)
	h.checkStorage(components)
	h.checkExtractors(components)

	// Bot-mode components are only checked when the bot runtime is configured.
	if h.deps.BotMode != "" {
		h.checkBotComponents(components)
	}

	ok := true
	for _, c := range components {
		if c.Status != "up" {
			ok = false
			break
		}
	}

	return ReadinessReport{OK: ok, Components: components}
}

func (h *healthService) checkPostgres(ctx context.Context, components map[string]ComponentStatus) {
	if h.deps.Postgres == nil {
		components["postgres"] = ComponentStatus{Status: "up"}
		return
	}
	if err := h.deps.Postgres.PingContext(ctx); err != nil {
		h.log.Warn("readiness: postgres ping failed", slog.String("error", err.Error()))
		components["postgres"] = ComponentStatus{Status: "down"}
		return
	}
	components["postgres"] = ComponentStatus{Status: "up"}
}

func (h *healthService) checkRedis(ctx context.Context, components map[string]ComponentStatus) {
	if h.deps.RedisPinger == nil {
		components["redis"] = ComponentStatus{Status: "up"}
		return
	}
	if err := h.deps.RedisPinger(ctx); err != nil {
		h.log.Warn("readiness: redis ping failed", slog.String("error", err.Error()))
		components["redis"] = ComponentStatus{Status: "down"}
		return
	}
	components["redis"] = ComponentStatus{Status: "up"}
}

func (h *healthService) checkStorage(components map[string]ComponentStatus) {
	if h.deps.DownloadDir == "" {
		components["storage"] = ComponentStatus{Status: "up"}
		return
	}
	// Verify the directory exists and is writable by creating a temp file.
	if err := os.MkdirAll(h.deps.DownloadDir, 0o755); err != nil {
		h.log.Warn("readiness: storage mkdir failed", slog.String("dir", h.deps.DownloadDir), slog.String("error", err.Error()))
		components["storage"] = ComponentStatus{Status: "down"}
		return
	}
	tmp, err := os.CreateTemp(h.deps.DownloadDir, ".readiness-*")
	if err != nil {
		h.log.Warn("readiness: storage writable check failed", slog.String("dir", h.deps.DownloadDir), slog.String("error", err.Error()))
		components["storage"] = ComponentStatus{Status: "down"}
		return
	}
	tmp.Close()
	os.Remove(tmp.Name())
	components["storage"] = ComponentStatus{Status: "up"}
}

func (h *healthService) checkExtractors(components map[string]ComponentStatus) {
	count := atomic.LoadInt32(&h.deps.ExtractorCount)
	if count == 0 {
		components["extractors"] = ComponentStatus{Status: "down"}
		return
	}
	components["extractors"] = ComponentStatus{Status: "up"}
}

func (h *healthService) checkBotComponents(components map[string]ComponentStatus) {
	if h.deps.BotPostgresReady.Load() {
		components["bot_postgres"] = ComponentStatus{Status: "up"}
	} else {
		components["bot_postgres"] = ComponentStatus{Status: "down"}
	}
	if h.deps.BotRedisReady.Load() {
		components["bot_redis"] = ComponentStatus{Status: "up"}
	} else {
		components["bot_redis"] = ComponentStatus{Status: "down"}
	}
	if h.deps.BotTelegramReachable.Load() {
		components["bot_telegram"] = ComponentStatus{Status: "up"}
	} else {
		components["bot_telegram"] = ComponentStatus{Status: "down"}
	}
}

// ---- Legacy health (preserved for backward compatibility) ----

// legacyHealthHandler serves GET /health. It aggregates liveness-style metrics.
// This route is retained during the transition; new consumers should use
// /health/live and /health/ready.
func (h *healthService) legacyHealthHandler(w http.ResponseWriter, r *http.Request) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	data := struct {
		Status     string                 `json:"status"`
		Version    string                 `json:"version"`
		UptimeSecs float64                `json:"uptime_secs"`
		MemAllocMB float64                `json:"mem_alloc_mb"`
		MemSysMB   float64                `json:"mem_sys_mb"`
		GCCycles   uint32                 `json:"gc_cycles"`
		Goroutines int                    `json:"goroutines"`
		GoMaxProcs int                    `json:"gomaxprocs"`
		NumCPU     int                    `json:"num_cpu"`
		Downloads  download.DownloadStats `json:"downloads"`
	}{
		Status:     "running",
		Version:    h.version,
		UptimeSecs: time.Since(h.startTime).Seconds(),
		MemAllocMB: float64(m.Alloc) / (1024 * 1024),
		MemSysMB:   float64(m.Sys) / (1024 * 1024),
		GCCycles:   m.NumGC,
		Goroutines: runtime.NumGoroutine(),
		GoMaxProcs: runtime.GOMAXPROCS(0),
		NumCPU:     runtime.NumCPU(),
		Downloads:  h.engine.Stats(),
	}
	WriteSuccess(w, data, 0)
}
