package api

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/outbound"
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
		Cache:        cache,
		TempStorage:  readTempStorage(options.TempDir),
		Dependencies: deps,
	}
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
