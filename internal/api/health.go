package api

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/outbound"
	psnet "github.com/shirou/gopsutil/v4/net"
)

type CacheStatsProvider interface{ Stats() extract.CacheStats }

type HealthOptions struct {
	Dependencies map[string]string
	Cache        CacheStatsProvider
	TempDir      string
	ActiveJobs   func() int
}

type SecurityOptions struct {
	Guard          URLGuard
	MaxOutputBytes int64
}

type RouterOptions struct {
	Health         HealthOptions
	Security       SecurityOptions
	Jobs           JobService
	ArtifactStore  ArtifactStore
	OutboundClient *outbound.Client
	Stats          *statsStore
}

type healthData struct {
	Status       string            `json:"status"`
	StartedAt    time.Time         `json:"started_at"`
	Uptime       string            `json:"uptime"`
	Process      processState      `json:"process"`
	System       systemState       `json:"system"`
	Runtime      runtimeState      `json:"runtime"`
	Jobs         jobsState         `json:"jobs"`
	Network      networkState      `json:"network"`
	Cache        cacheState        `json:"cache"`
	TempStorage  tempStorageState  `json:"temp_storage"`
	Dependencies map[string]string `json:"dependencies"`
}

type processState struct {
	Memory memoryState `json:"memory"`
}

type systemState struct {
	RAM     storageState `json:"ram"`
	Storage storageState `json:"storage"`
	CPU     cpuState     `json:"cpu"`
}

type runtimeState struct {
	GOOS       string `json:"goos"`
	GOARCH     string `json:"goarch"`
	Goroutines int    `json:"goroutines"`
	GOMAXPROCS int    `json:"gomaxprocs"`
}

type memoryState struct {
	HeapAllocBytes uint64 `json:"heap_alloc_bytes"`
	HeapAlloc      string `json:"heap_alloc"`
	SysBytes       uint64 `json:"sys_bytes"`
	Sys            string `json:"sys"`
	HeapObjects    uint64 `json:"heap_objects"`
}

type storageState struct {
	TotalBytes uint64 `json:"total_bytes"`
	Total      string `json:"total"`
	FreeBytes  uint64 `json:"free_bytes"`
	Free       string `json:"free"`
	UsedBytes  uint64 `json:"used_bytes"`
	Used       string `json:"used"`
}

type cpuState struct {
	Cores     int    `json:"cores"`
	Name      string `json:"name"`
	Arch      string `json:"arch"`
	UsageNote string `json:"usage_note,omitempty"`
}

type jobsState struct {
	Active int `json:"active"`
}

type networkState struct {
	InBytesTotal  uint64  `json:"in_bytes_total"`
	OutBytesTotal uint64  `json:"out_bytes_total"`
	InBPS         float64 `json:"in_bps"`
	OutBPS        float64 `json:"out_bps"`
	InHuman       string  `json:"in_human"`
	OutHuman      string  `json:"out_human"`
	InterfaceMode string  `json:"interface_mode"`
	UpdatedAt     string  `json:"updated_at"`
}

type cacheState struct {
	Entries        int    `json:"entries"`
	BytesUsed      int64  `json:"bytes_used"`
	BytesUsedHuman string `json:"bytes_used_human"`
}

type tempStorageState struct {
	Root           string `json:"root,omitempty"`
	Entries        int    `json:"entries"`
	BytesUsed      int64  `json:"bytes_used"`
	BytesUsedHuman string `json:"bytes_used_human"`
}

type healthCacheEntry struct {
	mu        sync.Mutex
	root      string
	expiresAt time.Time
	state     tempStorageState
}

var tempStorageCache healthCacheEntry

var networkCache = struct {
	mu          sync.Mutex
	initialized bool
	lastAt      time.Time
	lastIn      uint64
	lastOut     uint64
	snapshot    networkState
}{}

func buildHealthData(options HealthOptions) healthData {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	ram := readSystemRAM()
	storage := readStorage()
	cache := cacheState{}
	if options.Cache != nil {
		stats := options.Cache.Stats()
		cache = cacheState{Entries: stats.Entries, BytesUsed: stats.BytesUsed, BytesUsedHuman: humanBytesInt64(stats.BytesUsed)}
	}
	jobs := jobsState{}
	if options.ActiveJobs != nil {
		jobs.Active = options.ActiveJobs()
	}
	deps := map[string]string{}
	for key, value := range options.Dependencies {
		deps[key] = value
	}
	return healthData{
		Status:    "ok",
		StartedAt: startedAt,
		Uptime:    time.Since(startedAt).Round(time.Second).String(),
		Process:   processState{Memory: memoryState{HeapAllocBytes: mem.HeapAlloc, HeapAlloc: humanBytes(mem.HeapAlloc), SysBytes: mem.Sys, Sys: humanBytes(mem.Sys), HeapObjects: mem.HeapObjects}},
		System: systemState{
			RAM:     ram,
			Storage: storage,
			CPU:     cpuState{Cores: runtime.NumCPU(), Name: os.Getenv("PROCESSOR_IDENTIFIER"), Arch: runtime.GOARCH, UsageNote: "cpu usage percentage is not collected in the minimal build"},
		},
		Runtime:      runtimeState{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Goroutines: runtime.NumGoroutine(), GOMAXPROCS: runtime.GOMAXPROCS(0)},
		Jobs:         jobs,
		Network:      snapshotNetworkState(),
		Cache:        cache,
		TempStorage:  readTempStorage(options.TempDir),
		Dependencies: deps,
	}
}

func snapshotNetworkState() networkState {
	now := time.Now()

	loopback := map[string]struct{}{}
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		if (iface.Flags & net.FlagLoopback) != 0 {
			loopback[iface.Name] = struct{}{}
		}
	}

	counters, err := psnet.IOCounters(true)
	totalIn := uint64(0)
	totalOut := uint64(0)
	if err == nil {
		for _, item := range counters {
			if _, isLoopback := loopback[item.Name]; isLoopback {
				continue
			}
			totalIn += item.BytesRecv
			totalOut += item.BytesSent
		}
	}

	networkCache.mu.Lock()
	defer networkCache.mu.Unlock()

	state := networkCache.snapshot
	state.InBytesTotal = totalIn
	state.OutBytesTotal = totalOut
	state.InterfaceMode = "all_non_loopback_including_docker"
	state.UpdatedAt = now.Format(time.RFC3339)

	if networkCache.initialized {
		deltaSeconds := now.Sub(networkCache.lastAt).Seconds()
		if deltaSeconds > 0 {
			if totalIn >= networkCache.lastIn {
				state.InBPS = float64(totalIn-networkCache.lastIn) / deltaSeconds
			}
			if totalOut >= networkCache.lastOut {
				state.OutBPS = float64(totalOut-networkCache.lastOut) / deltaSeconds
			}
		}
	}

	state.InHuman = formatRate(state.InBPS)
	state.OutHuman = formatRate(state.OutBPS)

	networkCache.initialized = true
	networkCache.lastAt = now
	networkCache.lastIn = totalIn
	networkCache.lastOut = totalOut
	networkCache.snapshot = state

	return state
}

func formatRate(value float64) string {
	if value <= 0 {
		return "0 B/s"
	}
	units := []string{"B/s", "KB/s", "MB/s", "GB/s"}
	idx := 0
	for value >= 1024 && idx < len(units)-1 {
		value /= 1024
		idx++
	}
	return fmt.Sprintf("%.1f %s", value, units[idx])
}

func shouldRenderHealthHTML(r *http.Request) bool {
	if r == nil {
		return false
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "json" {
		return false
	}
	if format == "html" {
		return true
	}
	accept := strings.ToLower(strings.TrimSpace(r.Header.Get("Accept")))
	return strings.Contains(accept, "text/html")
}

func writeHealth(w http.ResponseWriter, r *http.Request, options HealthOptions) {
	if shouldRenderHealthHTML(r) {
		writeHealthHTML(w)
		return
	}
	writeSuccess(w, r, http.StatusOK, buildHealthData(options))
}

func writeHealthHTML(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Fetchmoona Health</title>
  <style>
    :root { --bg:#0b1020; --card:#111936; --fg:#e8eeff; --muted:#94a3b8; --ok:#22c55e; --accent:#38bdf8; }
    body{margin:0;font-family:ui-sans-serif,system-ui,-apple-system,Segoe UI,Roboto;background:linear-gradient(160deg,#0b1020,#111936 45%,#0f172a);color:var(--fg)}
    .wrap{max-width:980px;margin:24px auto;padding:0 16px}
    .head{display:flex;justify-content:space-between;align-items:flex-end;gap:12px;margin-bottom:16px}
    h1{margin:0;font-size:1.4rem}
    .muted{color:var(--muted);font-size:.9rem}
    .grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:12px}
    .card{background:rgba(17,25,54,.92);border:1px solid rgba(148,163,184,.18);border-radius:12px;padding:14px}
    .k{font-size:.8rem;color:var(--muted);text-transform:uppercase;letter-spacing:.08em}
    .v{font-size:1.35rem;margin-top:6px;font-weight:700}
    .ok{color:var(--ok)}
    .row{display:flex;justify-content:space-between;margin-top:8px;color:var(--muted);font-size:.9rem}
    .bar{height:8px;background:#0f172a;border-radius:999px;overflow:hidden;margin-top:10px}
    .fill{height:100%;background:linear-gradient(90deg,var(--accent),#60a5fa)}
  </style>
</head>
<body>
  <div class="wrap">
    <div class="head">
      <div>
        <h1>Fetchmoona Health</h1>
        <div class="muted">Realtime machine + app stats (jobs count only)</div>
      </div>
      <div class="muted" id="updated">-</div>
    </div>
    <div class="grid">
      <div class="card"><div class="k">Status</div><div class="v ok" id="status">-</div><div class="row"><span>Uptime</span><span id="uptime">-</span></div></div>
      <div class="card"><div class="k">Active Jobs</div><div class="v" id="jobs">0</div><div class="row"><span>Worker State</span><span id="gomax">-</span></div></div>
      <div class="card"><div class="k">Inbound Speed</div><div class="v" id="in">0 B/s</div><div class="row"><span>Total In</span><span id="inTotal">0</span></div></div>
      <div class="card"><div class="k">Outbound Speed</div><div class="v" id="out">0 B/s</div><div class="row"><span>Total Out</span><span id="outTotal">0</span></div></div>
      <div class="card"><div class="k">RAM Used</div><div class="v" id="ramUsed">-</div><div class="bar"><div class="fill" id="ramBar" style="width:0%"></div></div></div>
      <div class="card"><div class="k">Storage Used</div><div class="v" id="diskUsed">-</div><div class="bar"><div class="fill" id="diskBar" style="width:0%"></div></div></div>
    </div>
  </div>
  <script>
    const byId = (id) => document.getElementById(id);
    const formatTotal = (n) => {
      let v = Number(n || 0), u = ['B','KB','MB','GB','TB'], i = 0;
      while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
      return v.toFixed(1) + ' ' + u[i];
    };
    async function tick() {
      try {
        const res = await fetch('/health?format=json', { cache: 'no-store' });
        const payload = await res.json();
        const d = payload && payload.data ? payload.data : null;
        if (!d) return;
        byId('status').textContent = d.status || '-';
        byId('uptime').textContent = d.uptime || '-';
        byId('jobs').textContent = String((d.jobs && d.jobs.active) || 0);
        byId('gomax').textContent = 'GOMAXPROCS ' + (d.runtime ? d.runtime.gomaxprocs : '-');
        byId('in').textContent = d.network ? d.network.in_human : '0 B/s';
        byId('out').textContent = d.network ? d.network.out_human : '0 B/s';
        byId('inTotal').textContent = d.network ? formatTotal(d.network.in_bytes_total) : '0';
        byId('outTotal').textContent = d.network ? formatTotal(d.network.out_bytes_total) : '0';
        byId('updated').textContent = 'Updated: ' + new Date().toLocaleTimeString();
        const ramUsed = Number(d.system && d.system.ram ? d.system.ram.used_bytes : 0);
        const ramTotal = Number(d.system && d.system.ram ? d.system.ram.total_bytes : 0);
        const diskUsed = Number(d.system && d.system.storage ? d.system.storage.used_bytes : 0);
        const diskTotal = Number(d.system && d.system.storage ? d.system.storage.total_bytes : 0);
        byId('ramUsed').textContent = d.system && d.system.ram ? d.system.ram.used : '-';
        byId('diskUsed').textContent = d.system && d.system.storage ? d.system.storage.used : '-';
        byId('ramBar').style.width = ramTotal > 0 ? (Math.min(100, (ramUsed / ramTotal) * 100) + '%') : '0%';
        byId('diskBar').style.width = diskTotal > 0 ? (Math.min(100, (diskUsed / diskTotal) * 100) + '%') : '0%';
      } catch {}
    }
    tick();
    setInterval(tick, 2000);
  </script>
</body>
</html>`))
}

func readTempStorage(root string) tempStorageState {
	root = filepath.Clean(root)
	if root == "." || root == "" {
		root = os.TempDir()
	}
	tempStorageCache.mu.Lock()
	if tempStorageCache.root == root && time.Now().Before(tempStorageCache.expiresAt) {
		state := tempStorageCache.state
		tempStorageCache.mu.Unlock()
		return state
	}
	tempStorageCache.mu.Unlock()
	info, err := os.Stat(root)
	if err != nil {
		return tempStorageState{Root: root}
	}
	if !info.IsDir() {
		return tempStorageState{Root: root}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return tempStorageState{Root: root}
	}
	state := tempStorageState{Root: root}
	for _, entry := range entries {
		state.Entries++
		entryInfo, err := entry.Info()
		if err != nil {
			continue
		}
		if entryInfo.IsDir() {
			continue
		}
		state.BytesUsed += entryInfo.Size()
	}
	state.BytesUsedHuman = humanBytesInt64(state.BytesUsed)
	tempStorageCache.mu.Lock()
	tempStorageCache.root = root
	tempStorageCache.expiresAt = time.Now().Add(5 * time.Second)
	tempStorageCache.state = state
	tempStorageCache.mu.Unlock()
	return state
}

func readStorage() storageState {
	root := os.TempDir()
	total, free := diskUsage(root)
	used := uint64(0)
	if total >= free {
		used = total - free
	}
	return storageState{TotalBytes: total, Total: humanBytes(total), FreeBytes: free, Free: humanBytes(free), UsedBytes: used, Used: humanBytes(used)}
}

func readSystemRAM() storageState {
	total, free := memoryStatus()
	used := uint64(0)
	if total >= free {
		used = total - free
	}
	return storageState{TotalBytes: total, Total: humanBytes(total), FreeBytes: free, Free: humanBytes(free), UsedBytes: used, Used: humanBytes(used)}
}

func humanBytes(value uint64) string {
	return humanBytesInt64(int64(value))
}

func humanBytesInt64(value int64) string {
	if value < 1024 {
		return formatBytes(value, "B")
	}
	units := []string{"KB", "MB", "GB", "TB"}
	size := float64(value)
	unit := "B"
	for _, candidate := range units {
		size /= 1024
		unit = candidate
		if size < 1024 {
			break
		}
	}
	return formatFloatBytes(size, unit)
}

func formatBytes(value int64, unit string) string {
	return fmt.Sprintf("%d %s", value, unit)
}

func formatFloatBytes(value float64, unit string) string {
	return fmt.Sprintf("%.1f %s", value, unit)
}
