package http

import (
	"context"
	"encoding/json"
	"errors"
	"fetchmoona/internal/accounts"
	"fetchmoona/internal/browser"
	"fetchmoona/internal/downloader/engine"
	"fetchmoona/internal/providers/ytdlp"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/pprof"
	"os"
	"runtime"
	"strconv"
	"sync/atomic"
	"time"
)

// cookieHandler handles the /v1/cookies endpoints.
type cookieHandler struct {
	pool *browser.Pool
	log  *slog.Logger
}

func newCookieHandler(pool *browser.Pool, log *slog.Logger) *cookieHandler {
	return &cookieHandler{pool: pool, log: log}
}

type cookieRequest struct {
	Domain  string `json:"domain"`
	Cookies string `json:"cookies"`
}

// add handles POST /v1/cookies.
func (h *cookieHandler) add(w http.ResponseWriter, r *http.Request) {
	var req cookieRequest
	if decoded, derr := DecodeJSONBody[cookieRequest](w, r); derr != nil {
		respondDomainErr(r, w, derr)
		return
	} else {
		req = decoded
	}
	if req.Domain == "" || req.Cookies == "" {
		respondDomainErr(r, w, NewDomainError(ErrorCodeInvalidField, http.StatusBadRequest, "domain and cookies are required", nil, 0))
		return
	}

	id, err := h.pool.Add(req.Domain, req.Cookies)
	if err != nil {
		h.log.Warn("cookie add failed", slog.String("domain", req.Domain), slog.String("error", err.Error()))
		respondErr(r, w, http.StatusBadRequest, "bad_request", "could not add cookies (invalid format or domain)")
		return
	}
	respondOK(r, w, map[string]string{"id": id, "domain": req.Domain})
}

// list handles GET /v1/cookies, omitting raw cookie values.
func (h *cookieHandler) list(w http.ResponseWriter, r *http.Request) {
	accounts := h.pool.List()

	type accountView struct {
		ID        string    `json:"id"`
		Domain    string    `json:"domain"`
		Successes int64     `json:"successes"`
		Failures  int64     `json:"failures"`
		LastUsed  time.Time `json:"last_used"`
		CreatedAt time.Time `json:"created_at"`
	}

	views := make([]accountView, 0, len(accounts))
	for _, a := range accounts {
		views = append(views, accountView{
			ID:        a.ID,
			Domain:    a.Domain,
			Successes: a.Health.Successes,
			Failures:  a.Health.Failures,
			LastUsed:  a.LastUsed,
			CreatedAt: a.CreatedAt,
		})
	}
	respondOK(r, w, views)
}

// remove handles DELETE /v1/cookies/{id}.
func (h *cookieHandler) remove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !h.pool.Remove(id) {
		respondErr(r, w, http.StatusNotFound, "not_found", "cookie account not found")
		return
	}
	respondOK(r, w, map[string]string{"id": id, "status": "removed"})
}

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
	// PostgresPinger verifies the account store can reach PostgreSQL.
	PostgresPinger func(ctx context.Context) error

	// RedisPinger verifies shared Redis state when configured.
	RedisPinger func(ctx context.Context) error

	// DownloadDir is the configured storage path verified for writability.
	DownloadDir string

	// MinDiskSpaceGB is the minimum free space in GB before reporting down.
	MinDiskSpaceGB int

	// ExtractorCount reports the number of registered extractors. When 0
	// the component is down; the concrete value is populated from the
	// extractor registry at startup.
	ExtractorCount int32

	// RequireFFmpeg marks ffmpeg as a hard readiness dependency for merge
	// and audio conversion paths. When false, missing ffmpeg is reported as
	// degraded instead of failing readiness.
	RequireFFmpeg bool

	// RequireYTDLP marks yt-dlp as a hard readiness dependency for the
	// universal fallback extractor. When false, missing yt-dlp is degraded.
	RequireYTDLP bool

	// HMACConfigured reports whether a valid HMAC keyring is configured.
	// On loopback the component is always "up" (boot validation already
	// enforces the HMAC keyring for non-loopback binds).
	HMACConfigured bool

	// LoopbackBind indicates the process is listening only on loopback.
	// When false the HMAC component is required.
	LoopbackBind bool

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
	engine    *engine.Engine
	deps      *ReadinessDeps
	log       *slog.Logger
}

func newHealthService(version string, engine *engine.Engine, deps *ReadinessDeps, log *slog.Logger) *healthService {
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
	components := make(map[string]ComponentStatus, 13)

	h.checkPostgres(ctx, components)
	h.checkRedis(ctx, components)
	h.checkStorage(components)
	h.checkHMAC(components)
	h.checkExtractors(components)
	h.checkExecutables(components)

	// Bot-mode components are only checked when the bot runtime is configured.
	if h.deps.BotMode != "" {
		h.checkBotComponents(components)
	}

	ok := true
	for _, c := range components {
		if c.Status == "down" {
			ok = false
			break
		}
	}

	return ReadinessReport{OK: ok, Components: components}
}

func (h *healthService) checkPostgres(ctx context.Context, components map[string]ComponentStatus) {
	if h.deps.PostgresPinger == nil {
		components["postgres"] = ComponentStatus{Status: "up"}
		return
	}
	if err := h.deps.PostgresPinger(ctx); err != nil {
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
	// Check minimum free disk space when the floor is configured (D8).
	if h.deps.MinDiskSpaceGB > 0 {
		checker := engine.DefaultDiskSpaceChecker{}
		available, err := checker.GetAvailableSpace(h.deps.DownloadDir)
		if err != nil {
			h.log.Warn("readiness: storage disk-space check failed", slog.String("dir", h.deps.DownloadDir), slog.String("error", err.Error()))
			components["storage"] = ComponentStatus{Status: "down"}
			return
		}
		minBytes := engine.GBToBytes(h.deps.MinDiskSpaceGB)
		if int64(available) < int64(minBytes) {
			h.log.Warn("readiness: storage disk-space below floor",
				slog.String("dir", h.deps.DownloadDir),
				slog.Int64("available_gb", int64(available)/(1024*1024*1024)),
				slog.Int("required_gb", h.deps.MinDiskSpaceGB))
			components["storage"] = ComponentStatus{Status: "down"}
			return
		}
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

// checkHMAC verifies the HMAC signing keyring is configured when required.
// On loopback the keyring is optional (local development); on non-loopback
// binds boot-time validation already enforces it (D8: hmac_configured
// must be "up" when accounts are enabled except loopback).
func (h *healthService) checkHMAC(components map[string]ComponentStatus) {
	if h.deps.LoopbackBind {
		components["hmac"] = ComponentStatus{Status: "up"}
		return
	}
	if h.deps.HMACConfigured {
		components["hmac"] = ComponentStatus{Status: "up"}
	} else {
		components["hmac"] = ComponentStatus{Status: "down"}
	}
}

func (h *healthService) checkExtractors(components map[string]ComponentStatus) {
	count := atomic.LoadInt32(&h.deps.ExtractorCount)
	if count == 0 {
		components["extractors"] = ComponentStatus{Status: "down"}
		return
	}
	components["extractors"] = ComponentStatus{Status: "up"}
}

func (h *healthService) checkExecutables(components map[string]ComponentStatus) {
	if engine.Available() {
		components["ffmpeg"] = ComponentStatus{Status: "up"}
	} else if h.deps.RequireFFmpeg {
		components["ffmpeg"] = ComponentStatus{Status: "down"}
	} else {
		components["ffmpeg"] = ComponentStatus{Status: "degraded"}
	}
	if ytdlp.Available() {
		components["ytdlp"] = ComponentStatus{Status: "up"}
	} else if h.deps.RequireYTDLP {
		components["ytdlp"] = ComponentStatus{Status: "down"}
	} else {
		components["ytdlp"] = ComponentStatus{Status: "degraded"}
	}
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
		Status     string               `json:"status"`
		Version    string               `json:"version"`
		UptimeSecs float64              `json:"uptime_secs"`
		MemAllocMB float64              `json:"mem_alloc_mb"`
		MemSysMB   float64              `json:"mem_sys_mb"`
		GCCycles   uint32               `json:"gc_cycles"`
		Goroutines int                  `json:"goroutines"`
		GoMaxProcs int                  `json:"gomaxprocs"`
		NumCPU     int                  `json:"num_cpu"`
		Downloads  engine.DownloadStats `json:"downloads"`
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
	}
	if h.engine != nil {
		data.Downloads = h.engine.Stats()
	}
	WriteSuccess(w, data, 0)
}

// operatorRuntimeStore is the subset of RuntimeTaskStore needed by the
// internal operator runtime handler.
type operatorRuntimeStore interface {
	ListTasks(ctx context.Context, input accounts.ListRuntimeTasksInput) (accounts.RuntimeTaskPage, error)
	ListEvents(ctx context.Context, input accounts.ListRuntimeEventsInput) (accounts.RuntimeEventPage, error)
	RuntimeMetrics(ctx context.Context) (accounts.RuntimeMetrics, error)
}

// operatorRuntimeHandler serves internal operator runtime monitoring endpoints.
// These routes require a distinct internal operator capability; a public API key
// or browser-provided role field are never sufficient.
type operatorRuntimeHandler struct {
	store operatorRuntimeStore
	log   *slog.Logger
}

func newOperatorRuntimeHandler(store operatorRuntimeStore, log *slog.Logger) *operatorRuntimeHandler {
	return &operatorRuntimeHandler{store: store, log: log}
}

// ---- Tasks ----

// taskListResponse is the safe DTO for a paginated task list. It never
// includes raw source URLs, output paths, cookies, or request headers.
type taskListResponse struct {
	Tasks   []safeRuntimeTask `json:"tasks"`
	Page    int               `json:"page"`
	PerPage int               `json:"perPage"`
	Total   int               `json:"total"`
	HasMore bool              `json:"hasMore"`
}

// safeRuntimeTask is the operator-visible task projection. It deliberately
// excludes version (internal) and re-validates field safety.
type safeRuntimeTask struct {
	ID          string              `json:"id"`
	UserID      string              `json:"userId,omitempty"`
	Channel     accounts.Channel    `json:"channel"`
	Operation   string              `json:"operation"`
	Status      accounts.TaskStatus `json:"status"`
	SafeLabel   string              `json:"safeLabel,omitempty"`
	RetryCount  int                 `json:"retryCount"`
	FailureCode *string             `json:"failureCode,omitempty"`
	CreatedAt   time.Time           `json:"createdAt"`
	StartedAt   *time.Time          `json:"startedAt,omitempty"`
	CompletedAt *time.Time          `json:"completedAt,omitempty"`
}

func (h *operatorRuntimeHandler) listTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	input := accounts.ListRuntimeTasksInput{
		Page:    parseIntParam(q.Get("page"), 1),
		PerPage: parseIntParam(q.Get("perPage"), 20),
	}

	if statusStr := q.Get("status"); statusStr != "" {
		input.Status = statusStr
	}
	if channelStr := q.Get("channel"); channelStr != "" {
		input.Channel = channelStr
	}
	if opStr := q.Get("operation"); opStr != "" {
		input.Operation = opStr
	}
	// AccountID is never read from query params; it is always server-resolved
	// from the trusted operator capability. Operator routes see all tasks.

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	page, err := h.store.ListTasks(ctx, input)
	if err != nil {
		h.log.Error("operator: list tasks failed", slog.String("error", err.Error()))
		respondErr(r, w, http.StatusInternalServerError, "internal_error", "failed to list tasks")
		return
	}

	safeTasks := make([]safeRuntimeTask, len(page.Tasks))
	for i, t := range page.Tasks {
		safeTasks[i] = safeRuntimeTask{
			ID:          t.ID,
			UserID:      t.UserID,
			Channel:     t.Channel,
			Operation:   t.Operation,
			Status:      t.Status,
			SafeLabel:   t.SafeLabel,
			RetryCount:  t.RetryCount,
			FailureCode: &t.FailureCode,
			CreatedAt:   t.CreatedAt,
			StartedAt:   t.StartedAt,
			CompletedAt: t.CompletedAt,
		}
	}

	respondOK(r, w, taskListResponse{
		Tasks:   safeTasks,
		Page:    page.Page,
		PerPage: page.PerPage,
		Total:   page.Total,
		HasMore: page.HasMore,
	})
}

// ---- Events ----

// eventListResponse is the safe DTO for a paginated event list.
type eventListResponse struct {
	Events  []safeRuntimeEvent `json:"events"`
	Page    int                `json:"page"`
	PerPage int                `json:"perPage"`
	Total   int                `json:"total"`
	HasMore bool               `json:"hasMore"`
}

// safeRuntimeEvent is the operator-visible event projection.
type safeRuntimeEvent struct {
	ID         int64     `json:"id"`
	TaskID     string    `json:"taskId"`
	UserID     string    `json:"userId,omitempty"`
	EventType  string    `json:"eventType"`
	Severity   string    `json:"severity"`
	SafeDetail string    `json:"safeDetail,omitempty"`
	OccurredAt time.Time `json:"occurredAt"`
}

func (h *operatorRuntimeHandler) listEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	input := accounts.ListRuntimeEventsInput{
		Page:    parseIntParam(q.Get("page"), 1),
		PerPage: parseIntParam(q.Get("perPage"), 20),
	}

	if typeStr := q.Get("type"); typeStr != "" {
		input.EventType = typeStr
	}
	if severityStr := q.Get("severity"); severityStr != "" {
		input.Severity = severityStr
	}
	if taskID := q.Get("taskId"); taskID != "" {
		input.TaskID = taskID
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	page, err := h.store.ListEvents(ctx, input)
	if err != nil {
		h.log.Error("operator: list events failed", slog.String("error", err.Error()))
		respondErr(r, w, http.StatusInternalServerError, "internal_error", "failed to list events")
		return
	}

	safeEvents := make([]safeRuntimeEvent, len(page.Events))
	for i, e := range page.Events {
		safeEvents[i] = safeRuntimeEvent{
			ID:         e.ID,
			TaskID:     e.TaskID,
			UserID:     e.UserID,
			EventType:  string(e.EventType),
			Severity:   string(e.Severity),
			SafeDetail: e.SafeDetail,
			OccurredAt: e.OccurredAt,
		}
	}

	respondOK(r, w, eventListResponse{
		Events:  safeEvents,
		Page:    page.Page,
		PerPage: page.PerPage,
		Total:   page.Total,
		HasMore: page.HasMore,
	})
}

// ---- Metrics ----

// runtimeMetricsResponse is the safe DTO for aggregate operator metrics.
type runtimeMetricsResponse struct {
	TotalTasks     int            `json:"totalTasks"`
	ActiveTasks    int            `json:"activeTasks"`
	CompletedTasks int            `json:"completedTasks"`
	FailedTasks    int            `json:"failedTasks"`
	RecentFailures int            `json:"recentFailures"`
	ByChannel      map[string]int `json:"byChannel"`
	ByOperation    map[string]int `json:"byOperation"`
}

func (h *operatorRuntimeHandler) metrics(w http.ResponseWriter, r *http.Request) {
	empty := runtimeMetricsResponse{
		ByChannel:   make(map[string]int),
		ByOperation: make(map[string]int),
	}

	m, err := h.store.RuntimeMetrics(r.Context())
	if err != nil {
		h.log.Error("operator: runtime metrics failed", slog.String("error", err.Error()))
		respondOK(r, w, empty)
		return
	}

	resp := runtimeMetricsResponse{
		TotalTasks:     m.Total,
		ActiveTasks:    m.Active,
		CompletedTasks: m.Completed,
		FailedTasks:    m.Failed,
		RecentFailures: m.RecentFailures,
		ByChannel:      m.ByChannel,
		ByOperation:    m.ByOperation,
	}
	if resp.ByChannel == nil {
		resp.ByChannel = make(map[string]int)
	}
	if resp.ByOperation == nil {
		resp.ByOperation = make(map[string]int)
	}
	respondOK(r, w, resp)
}

// ---- Health ----

// runtimeHealthResponse exposes safe dependency and runtime health for
// operator monitoring. It never includes secrets, DSNs, hostnames, or
// stack traces.
type runtimeHealthResponse struct {
	OK         bool                       `json:"ok"`
	Components map[string]componentStatus `json:"components"`
}

type componentStatus struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

func (h *operatorRuntimeHandler) health(w http.ResponseWriter, r *http.Request) {
	resp := runtimeHealthResponse{
		OK:         true,
		Components: make(map[string]componentStatus),
	}

	// Verify PostgreSQL is reachable via the runtime projection tables.
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	_, err := h.store.ListTasks(ctx, accounts.ListRuntimeTasksInput{
		Page:    1,
		PerPage: 1,
	})
	if err != nil {
		resp.OK = false
		resp.Components["postgres_runtime"] = componentStatus{
			Status:  "down",
			Message: "runtime projection unavailable",
		}
	} else {
		resp.Components["postgres_runtime"] = componentStatus{Status: "up"}
	}

	respondOK(r, w, resp)
}

// ---- Helpers ----

// parseIntParam parses a query string value to int with a default.
func parseIntParam(v string, defaultVal int) int {
	if v == "" {
		return defaultVal
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return defaultVal
	}
	if n > 100 {
		n = 100
	}
	return n
}

type operatorUserStore interface {
	ListUsers(context.Context, accounts.ListUsersInput) (accounts.UserPage, error)
	GetUser(context.Context, string) (accounts.User, error)
	GetDailyUsage(context.Context, string) (accounts.DailyUsage, error)
	ListUsageEvents(context.Context, accounts.ListUsageEventsInput) (accounts.UsageEventPage, error)
	ListAuditEvents(context.Context, string, int) ([]accounts.AuditEventRecord, error)
	SetUserPlan(context.Context, string, accounts.Plan, accounts.AuditEvent) error
	SetUserStatus(context.Context, string, accounts.UserStatus, accounts.AuditEvent) error
}

type operatorUsersHandler struct {
	store operatorUserStore
	log   *slog.Logger
}

type operatorUser struct {
	ID              string              `json:"id"`
	Email           string              `json:"email"`
	Username        string              `json:"username"`
	Role            accounts.UserRole   `json:"role"`
	Plan            accounts.Plan       `json:"plan"`
	DailyQuotaLimit int                 `json:"dailyQuotaLimit"`
	Status          accounts.UserStatus `json:"status"`
	CreatedAt       time.Time           `json:"createdAt"`
	UpdatedAt       time.Time           `json:"updatedAt"`
	TodayUsed       int                 `json:"todayUsed"`
}

func newOperatorUsersHandler(store operatorUserStore, log *slog.Logger) *operatorUsersHandler {
	return &operatorUsersHandler{store: store, log: log}
}

func (h *operatorUsersHandler) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, err := h.store.ListUsers(r.Context(), accounts.ListUsersInput{
		Page: parseIntParam(q.Get("page"), 1), PerPage: parseIntParam(q.Get("perPage"), 20),
		Search: q.Get("search"), Plan: accounts.Plan(q.Get("plan")), Status: accounts.UserStatus(q.Get("status")),
	})
	if err != nil {
		h.respondError(r, w, err)
		return
	}
	users := make([]operatorUser, 0, len(page.Users))
	for _, user := range page.Users {
		usage, usageErr := h.store.GetDailyUsage(r.Context(), user.ID)
		if usageErr != nil {
			h.log.Warn("operator: load user usage", slog.String("user_id", user.ID), slog.String("error", usageErr.Error()))
		}
		users = append(users, toOperatorUser(user, usage.TotalUsed))
	}
	respondOK(r, w, map[string]any{"users": users, "page": page.Page, "perPage": page.PerPage, "total": page.Total, "hasMore": page.HasMore})
}

func (h *operatorUsersHandler) detail(w http.ResponseWriter, r *http.Request) {
	userID := r.PathValue("id")
	user, err := h.store.GetUser(r.Context(), userID)
	if err != nil {
		h.respondError(r, w, err)
		return
	}
	usage, err := h.store.GetDailyUsage(r.Context(), userID)
	if err != nil {
		h.respondError(r, w, err)
		return
	}
	audit, err := h.store.ListAuditEvents(r.Context(), userID, 50)
	if err != nil {
		h.respondError(r, w, err)
		return
	}
	respondOK(r, w, map[string]any{
		"user":  toOperatorUser(user, usage.TotalUsed),
		"usage": map[string]int{"used": usage.TotalUsed, "limit": user.DailyQuotaLimit, "webUsed": usage.WebUsed, "apiUsed": usage.APIUsed, "telegramUsed": usage.TelegramUsed},
		"audit": audit,
	})
}

func (h *operatorUsersHandler) activity(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, err := h.store.ListUsageEvents(r.Context(), accounts.ListUsageEventsInput{UserID: r.PathValue("id"), Page: parseIntParam(q.Get("page"), 1), PerPage: parseIntParam(q.Get("perPage"), 20), Search: q.Get("search")})
	if err != nil {
		h.respondError(r, w, err)
		return
	}
	respondOK(r, w, page)
}

func (h *operatorUsersHandler) setPlan(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Plan   accounts.Plan `json:"plan"`
		Reason string        `json:"reason"`
	}
	if decoded, derr := DecodeJSONBody[struct {
		Plan   accounts.Plan `json:"plan"`
		Reason string        `json:"reason"`
	}](w, r); derr != nil {
		respondDomainErr(r, w, derr)
		return
	} else {
		input = decoded
	}
	actor, _ := InternalOperatorActorFromContext(r.Context())
	err := h.store.SetUserPlan(r.Context(), r.PathValue("id"), input.Plan, accounts.AuditEvent{ActorUserID: actor.UserID, ActorKind: "user", Reason: input.Reason})
	if err != nil && !errors.Is(err, accounts.ErrUserPlanUnchanged) {
		h.respondError(r, w, err)
		return
	}
	respondOK(r, w, map[string]string{"plan": string(input.Plan)})
}

func (h *operatorUsersHandler) setStatus(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Status accounts.UserStatus `json:"status"`
		Reason string              `json:"reason"`
	}
	if decoded, derr := DecodeJSONBody[struct {
		Status accounts.UserStatus `json:"status"`
		Reason string              `json:"reason"`
	}](w, r); derr != nil {
		respondDomainErr(r, w, derr)
		return
	} else {
		input = decoded
	}
	actor, _ := InternalOperatorActorFromContext(r.Context())
	err := h.store.SetUserStatus(r.Context(), r.PathValue("id"), input.Status, accounts.AuditEvent{ActorUserID: actor.UserID, ActorKind: "user", TargetUserID: r.PathValue("id"), Reason: input.Reason})
	if err != nil && !errors.Is(err, accounts.ErrUserStatusUnchanged) {
		h.respondError(r, w, err)
		return
	}
	respondOK(r, w, map[string]string{"status": string(input.Status)})
}

func (h *operatorUsersHandler) respondError(r *http.Request, w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, accounts.ErrUserNotFound):
		respondErr(r, w, http.StatusNotFound, "not_found", "user not found")
	case errors.Is(err, accounts.ErrInvalidUserID), errors.Is(err, accounts.ErrInvalidPlan), errors.Is(err, accounts.ErrInvalidUserStatus):
		respondErr(r, w, http.StatusBadRequest, "invalid_request", err.Error())
	default:
		h.log.Error("operator users error", slog.String("error", err.Error()))
		respondErr(r, w, http.StatusInternalServerError, "internal_error", "operator user operation failed")
	}
}

func toOperatorUser(user accounts.User, todayUsed int) operatorUser {
	return operatorUser{ID: user.ID, Email: user.Email, Username: user.Username, Role: user.Role, Plan: user.Plan, DailyQuotaLimit: user.DailyQuotaLimit, Status: user.Status, CreatedAt: user.CreatedAt, UpdatedAt: user.UpdatedAt, TodayUsed: todayUsed}
}

// registerPprof registers pprof profiling endpoints on the given mux.
// Endpoints are only registered when the DEBUG environment variable is set to "1",
// keeping profiling disabled in production by default.
//
// Registered endpoints:
//   - /debug/pprof/          - index page with links to all profiles
//   - /debug/pprof/cmdline   - running program's command line
//   - /debug/pprof/profile   - CPU profile (30s by default, ?seconds=N)
//   - /debug/pprof/symbol    - symbol lookup
//   - /debug/pprof/trace     - execution trace (?seconds=N)
//   - /debug/pprof/heap      - heap memory allocations (via Index handler)
//   - /debug/pprof/goroutine - goroutine stack traces (via Index handler)
//   - /debug/pprof/block     - blocking profile (via Index handler)
//   - /debug/pprof/mutex     - mutex contention profile (via Index handler)
//   - /debug/pprof/allocs    - memory allocations (via Index handler)
func registerPprof(mux *http.ServeMux, log *slog.Logger) {
	if os.Getenv("DEBUG") != "1" {
		return
	}
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	log.Info("pprof profiling endpoints enabled at /debug/pprof/")
}

// GenerateOpenAPISpec returns the mounted public, browser, and internal contract.
func GenerateOpenAPISpec() map[string]any {
	paths := map[string]any{}
	for _, route := range []string{
		"/health", "/health/live", "/health/ready", "/v1/openapi.json",
		"/v1/extract", "/v1/download", "/v1/download/{id}", "/v1/download/{id}/file", "/v1/merge", "/v1/convert",
		"/v1/web/extract", "/v1/web/download", "/v1/web/download/{id}", "/v1/web/download/{id}/file", "/v1/web/merge", "/v1/web/convert",
		"/v1/web/auth/config", "/v1/web/auth/register", "/v1/web/auth/login", "/v1/web/auth/oauth", "/v1/web/auth/google/reauth", "/v1/web/auth/me", "/v1/web/auth/profile", "/v1/web/auth/password", "/v1/web/auth/verify-password",
		"/v1/web/account/usage", "/v1/web/account/activity", "/v1/web/account/telegram", "/v1/web/account/telegram/link-code", "/v1/web/account/telegram/link",
		"/v1/web/account/keys", "/v1/web/account/keys/{id}", "/v1/web/account/keys/{id}/rotate",
		"/v1/internal/operator/users", "/v1/internal/operator/users/{id}", "/v1/internal/operator/users/{id}/activity", "/v1/internal/operator/users/{id}/plan", "/v1/internal/operator/users/{id}/status",
		"/v1/internal/operator/runtime/tasks", "/v1/internal/operator/runtime/events", "/v1/internal/operator/runtime/metrics", "/v1/internal/operator/runtime/health",
	} {
		paths[route] = map[string]any{"description": "Mounted route"}
	}
	return map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":       "FetchMoona API",
			"version":     "4.1.0",
			"description": "Programmatic media endpoints use X-User-API-Key. Browser routes use Nuxt HMAC. Free plans cannot create API keys.",
		},
		"paths": paths,
	}
}

func openAPIHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_ = json.NewEncoder(w).Encode(GenerateOpenAPISpec())
}
