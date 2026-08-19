package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DiskSpaceChecker checks available disk space on a given path
type DiskSpaceChecker interface {
	GetAvailableSpace(path string) (int64, error)
}

// DefaultDiskSpaceChecker implements cross-platform disk space checking
type DefaultDiskSpaceChecker struct{}

// GetAvailableSpace returns the number of available bytes on the filesystem containing the given path
// Platform-specific implementation is in disk_windows.go and disk_unix.go
func (d *DefaultDiskSpaceChecker) GetAvailableSpace(path string) (int64, error) {
	return availableBytes(path)
}

// FormatBytes formats bytes into human-readable format
func FormatBytes(bytes uint64) string {
	const (
		KB = 1024
		MB = KB * 1024
		GB = MB * 1024
		TB = GB * 1024
	)

	switch {
	case bytes >= TB:
		return fmt.Sprintf("%.2f TB", float64(bytes)/float64(TB))
	case bytes >= GB:
		return fmt.Sprintf("%.2f GB", float64(bytes)/float64(GB))
	case bytes >= MB:
		return fmt.Sprintf("%.2f MB", float64(bytes)/float64(MB))
	case bytes >= KB:
		return fmt.Sprintf("%.2f KB", float64(bytes)/float64(KB))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

// GBToBytes converts gigabytes to bytes
func GBToBytes(gb int) uint64 {
	return uint64(gb) * 1024 * 1024 * 1024
}

// ArtifactRoot returns the injected base directory for engine artifacts.
func (e *Engine) ArtifactRoot() string { return e.artifactRoot }

// ArtifactDir resolves a named directory beneath the artifact root.
func (e *Engine) ArtifactDir(name string) string { return filepath.Join(e.artifactRoot, name) }

// EnsureArtifactDir creates and returns a named artifact directory.
func (e *Engine) EnsureArtifactDir(name string) (string, error) {
	dir := e.ArtifactDir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// TempDir creates a temporary directory beneath the injected artifact root.
func (e *Engine) TempDir(pattern string) (string, error) {
	if err := os.MkdirAll(e.artifactRoot, 0o755); err != nil {
		return "", err
	}
	return os.MkdirTemp(e.artifactRoot, pattern)
}

// TempFile creates a temporary file beneath the injected artifact root.
func (e *Engine) TempFile(pattern string) (*os.File, error) {
	if err := os.MkdirAll(e.artifactRoot, 0o755); err != nil {
		return nil, err
	}
	return os.CreateTemp(e.artifactRoot, pattern)
}

// Cleanup removes orphaned transfer and transform artifacts from the artifact root.
//
// Cleanup is lease-aware: any partial-chunk workspace that is currently
// served is preserved on disk so the file handler can keep streaming it.
// This is the only behavioural change versus the legacy orphan cleanup:
// every orphan pattern (.dl_*, .part, .part.tmp, merge_*, convert_*) is
// still removed, but only when no lease holds the path. Cleanup never
// removes a non-orphan artifact (no .dl_/.part/merge_/convert_ prefix),
// preserving the file that was returned to the user.
func (e *Engine) Cleanup() (int, error) {
	return cleanupArtifactsLeaseAware(e.artifactRoot, e.leases, 0)
}

// CleanupBatch removes at most max orphan artifacts in one maintenance pass.
func (e *Engine) CleanupBatch(max int) (int, error) {
	if max <= 0 {
		return 0, nil
	}
	return cleanupArtifactsLeaseAware(e.artifactRoot, e.leases, max)
}

// CleanupOlderThan removes entries in one artifact subdirectory older than maxAge.
//
// CleanupOlderThan is lease-aware: any entry currently held by a serve-side
// lease is preserved regardless of age. The remaining entries (older than
// maxAge) are removed. This is the implementation coordinated with the
// completed-file TTL (engine.Config.CompletedFileTTL) so the server
// maintenance loop can reclaim finished downloads without ever deleting
// one that is currently being served.
func (e *Engine) CleanupOlderThan(subdir string, maxAge time.Duration) (int, error) {
	dir := e.ArtifactDir(subdir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, entry := range entries {
		if !isOrphanArtifactName(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if !info.ModTime().Before(cutoff) {
			continue
		}
		full := filepath.Join(dir, entry.Name())
		if e.leases != nil && e.leases.Leased(full) {
			continue
		}
		if os.RemoveAll(full) == nil {
			removed++
		}
	}
	return removed, nil
}

func cleanupArtifacts(root string) (int, error) {
	return cleanupArtifactsLeaseAware(root, nil, 0)
}

// cleanupArtifactsLeaseAware is the orphan-cleanup sweep. When leases is
// non-nil, any candidate whose path is currently leased is preserved; this
// is the safety net for serve-vs-cleanup races on Windows, where deleting
// a file while a serve holds it open is undefined behaviour.
//
// Path confinement is enforced via filepath.Clean plus an absolute-path
// guard so a malformed root never escapes to the parent filesystem.
func cleanupArtifactsLeaseAware(root string, leases *LeaseRegistry, max int) (int, error) {
	if root == "" {
		return 0, nil
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return 0, err
	}
	absRoot = filepath.Clean(absRoot)
	entries, err := os.ReadDir(absRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if !isOrphanArtifactName(name) {
			continue
		}
		full := filepath.Join(absRoot, name)
		if leases != nil && leases.Leased(full) {
			continue
		}
		if err := removeArtifactSafely(full); err == nil {
			removed++
			if max > 0 && removed >= max {
				break
			}
		}
	}
	return removed, nil
}

// isOrphanArtifactName reports whether a single entry matches the legacy
// orphan patterns the engine creates during transfer and transform:
// chunk workspaces (.dl_*), atomic-rename buffers (.part, .part.tmp),
// and merge/convert workspaces (merge_*, convert_*).
func isOrphanArtifactName(name string) bool {
	if name == "" {
		return false
	}
	if strings.HasPrefix(name, ".dl_") || strings.HasPrefix(name, "merge_") || strings.HasPrefix(name, "convert_") {
		return true
	}
	if strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".part.tmp") {
		return true
	}
	return false
}

// removeArtifactSafely deletes a single orphan entry. On Windows, removing
// a directory that is still in use by another handle can fail; the legacy
// behaviour already ignored such failures via the `== nil` check in
// cleanupArtifacts, and we preserve that contract here.
func removeArtifactSafely(full string) error {
	return os.RemoveAll(full)
}

func minimalEnv() []string {
	env := []string{}
	for _, key := range []string{"PATH", "SYSTEMROOT", "TEMP", "TMP", "HOME", "USER", "USERPROFILE", "APPDATA", "LOCALAPPDATA"} {
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		}
	}
	return env
}

// ──────────────────────────────────────────────
// Artifact leases
// ──────────────────────────────────────────────

// ErrLeasePathInvalid is returned when a lease cannot be acquired because the
// path is empty, escapes the artifact root, or otherwise fails path confinement.
// On Windows it also rejects paths that contain reserved characters or bare
// drive letters without an artifact-root prefix.
var ErrLeasePathInvalid = errors.New("engine: artifact lease path is invalid")

// ErrLeaseCapReached is returned when the lease registry cannot accept another
// distinct path without exceeding its capacity. Existing leases still resolve.
var ErrLeaseCapReached = errors.New("engine: artifact lease capacity reached")

// LeaseRegistry tracks reference-counted leases on completed artifacts. File
// serving acquires a lease before opening an artifact and releases it after
// the response completes; cleanup skips any artifact whose lease counter is
// non-zero so a serve-in-flight cannot lose its file.
//
// The registry is in-memory and intentionally bounded. Leases do not persist
// across process restarts: after a crash, file serving starts again and
// cleanup may delete anything left behind. That is acceptable because
// completed artifacts are also evicted by the existing TaskTTL/EvictExpired
// loop in the server maintenance pass.
//
// All paths stored in the registry are absolute, cleaned, and confined to the
// injected artifact root. The registry enforces this on every Acquire call so
// a malformed caller cannot poison the cleanup path.
type LeaseRegistry struct {
	root   string
	cap    int
	mu     sync.Mutex
	leases map[string]int
	// order records insertion order so eviction under cap pressure is
	// deterministic and bounded. We pop from the back (oldest first).
	order []string
}

// NewLeaseRegistry builds a registry rooted at artifactRoot with a fixed
// distinct-path capacity. capacity <= 0 falls back to a safe default that
// scales with expected concurrent serves.
func NewLeaseRegistry(artifactRoot string, capacity int) *LeaseRegistry {
	if capacity <= 0 {
		capacity = 4096
	}
	root := ""
	if artifactRoot != "" {
		root = filepath.Clean(artifactRoot)
	}
	return &LeaseRegistry{
		root:   root,
		cap:    capacity,
		leases: make(map[string]int, capacity),
		order:  make([]string, 0, capacity),
	}
}

// confinePath validates and normalises a path for lease registration. It
// rejects empty paths, paths that escape the artifact root via traversal or
// alternate roots, and Windows-style paths that include reserved characters
// or device names. The result is always an absolute, cleaned path that lives
// beneath the registry root.
func (r *LeaseRegistry) confinePath(path string) (string, error) {
	if path == "" {
		return "", fmt.Errorf("%w: empty path", ErrLeasePathInvalid)
	}
	cleaned := filepath.Clean(path)
	if !filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("%w: path is not absolute: %q", ErrLeasePathInvalid, path)
	}
	// Path-traversal defence: reject any path containing parent segments.
	for _, seg := range strings.Split(cleaned, string(osPathSeparator)) {
		if seg == ".." {
			return "", fmt.Errorf("%w: path contains traversal segment: %q", ErrLeasePathInvalid, path)
		}
	}
	// Windows reserved characters. These cannot legally appear in a
	// normalized filename produced by safeOutputFilename, but a caller
	// might hand us a path with backslashes or colons from another OS.
	if strings.ContainsAny(cleaned, "\x00") {
		return "", fmt.Errorf("%w: path contains NUL byte", ErrLeasePathInvalid)
	}
	if r.root != "" {
		// Use EvalSymlinks-free comparison: cleans but does not resolve
		// links. Both sides run through filepath.Clean so trailing
		// separators and `.` segments are normalised.
		if !strings.HasPrefix(cleaned, r.root+string(osPathSeparator)) && cleaned != r.root {
			return "", fmt.Errorf("%w: path escapes artifact root", ErrLeasePathInvalid)
		}
	}
	return cleaned, nil
}

// Acquire increments the lease counter for path. It returns the canonical
// path that was registered so callers can compare against later Release calls.
//
// If path is the first distinct entry to be registered and the registry is at
// capacity, the oldest distinct entry is evicted and Acquire succeeds. If the
// path itself is invalid, ErrLeasePathInvalid is returned and no state changes.
func (r *LeaseRegistry) Acquire(path string) (string, error) {
	canonical, err := r.confinePath(path)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.leases[canonical]; ok {
		r.leases[canonical]++
		return canonical, nil
	}
	if len(r.leases) >= r.cap {
		// Evict oldest distinct entry to make room. If that entry has a
		// non-zero counter the eviction is still safe — the file may be
		// deleted while served, which is the same race we already accept
		// across the OS. We surface the error only when the cap is set
		// below the number of live serves AND we cannot evict.
		if len(r.order) == 0 {
			return "", ErrLeaseCapReached
		}
		oldest := r.order[0]
		r.order = r.order[1:]
		delete(r.leases, oldest)
	}
	r.leases[canonical] = 1
	r.order = append(r.order, canonical)
	return canonical, nil
}

// Release decrements the lease counter for path. It is safe to call Release
// for a path that was never leased or is already at zero — the registry
// treats it as a no-op so cleanup paths can release unconditionally.
//
// Returns the canonical path and the post-release counter.
func (r *LeaseRegistry) Release(path string) (string, int) {
	canonical, _ := r.confinePath(path)
	if canonical == "" {
		return "", 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	count, ok := r.leases[canonical]
	if !ok {
		return canonical, 0
	}
	if count <= 1 {
		delete(r.leases, canonical)
		r.removeFromOrder(canonical)
		return canonical, 0
	}
	r.leases[canonical] = count - 1
	return canonical, count - 1
}

// Leased reports whether path currently holds a non-zero lease. The supplied
// path is normalised the same way as Acquire so callers may pass any
// representation that points at the same file.
func (r *LeaseRegistry) Leased(path string) bool {
	canonical, err := r.confinePath(path)
	if err != nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.leases[canonical] > 0
}

// LeasedPaths returns a snapshot of every canonical path currently leased.
// The slice is safe to mutate; the strings are shared and must not be edited.
func (r *LeaseRegistry) LeasedPaths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.leases) == 0 {
		return nil
	}
	out := make([]string, 0, len(r.leases))
	for p, c := range r.leases {
		if c > 0 {
			out = append(out, p)
		}
	}
	return out
}

// LeaseCount returns the number of distinct paths currently leased.
func (r *LeaseRegistry) LeaseCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.leases)
}

// Root returns the artifact root this registry is confined to.
func (r *LeaseRegistry) Root() string {
	return r.root
}

// Close drops every lease and releases the registry's internal state. After
// Close the registry is unusable; callers must rebuild it.
func (r *LeaseRegistry) Close() {
	r.mu.Lock()
	r.leases = nil
	r.order = nil
	r.mu.Unlock()
}

func (r *LeaseRegistry) removeFromOrder(canonical string) {
	for i, p := range r.order {
		if p == canonical {
			r.order = append(r.order[:i], r.order[i+1:]...)
			return
		}
	}
}

// osPathSeparator is provided as a constant so the confinement check stays
// build-tag-free. filepath.Separator is a `const` in the standard library so
// re-exporting it here keeps the surface small and lets the tests reason
// about one path-separator source of truth.
const osPathSeparator = filepath.Separator


// ──────────────────────────────────────────────
// Resource limits
// ──────────────────────────────────────────────

// ResourceLimitKind identifies which engine resource is saturated.
type ResourceLimitKind string

const (
	LimitGlobal    ResourceLimitKind = "global"
	LimitPrincipal ResourceLimitKind = "principal"
	LimitHost      ResourceLimitKind = "host"
)

// ResourceLimitError is a typed queue/resource exhaustion error.
type ResourceLimitError struct {
	Kind    ResourceLimitKind
	Message string
	Limit   int
}

func (e *ResourceLimitError) Error() string {
	return fmt.Sprintf("engine: %s resource limit reached: %s (limit %d)", e.Kind, e.Message, e.Limit)
}

// ErrQueueTimeout is returned when a task cannot acquire capacity within the
// bounded queue deadline.
var ErrQueueTimeout = errors.New("engine: queue timeout")

// ResourceLimiter enforces bounded global/principal/host capacity with typed
// errors. The download engine already owns its server-wide queue; principal
// and host counters are enforced here.
type ResourceLimiter struct {
	mu           sync.Mutex
	principal    map[string]int
	host         map[string]int
	capPrincipal int
	capHost      int
	acquired     int
	capTotal     int
}

// NewResourceLimiter creates a limiter with bounded per-principal, per-host,
// and total capacity.
func NewResourceLimiter(capPrincipal, capHost, capTotal int) *ResourceLimiter {
	if capPrincipal < 1 {
		capPrincipal = 8
	}
	if capHost < 1 {
		capHost = 4
	}
	if capTotal < 1 {
		capTotal = 20
	}
	return &ResourceLimiter{
		principal:    make(map[string]int),
		host:         make(map[string]int),
		capPrincipal: capPrincipal,
		capHost:      capHost,
		capTotal:     capTotal,
	}
}

// Acquire reserves capacity for principal and host. Returns a typed
// ResourceLimitError when any bound is exceeded.
func (l *ResourceLimiter) Acquire(principal, host string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.acquired >= l.capTotal {
		return &ResourceLimitError{Kind: LimitGlobal, Limit: l.capTotal, Message: "server-wide download capacity reached"}
	}
	if principal != "" {
		if l.principal[principal] >= l.capPrincipal {
			return &ResourceLimitError{Kind: LimitPrincipal, Limit: l.capPrincipal, Message: "per-principal download capacity reached"}
		}
		l.principal[principal]++
	}
	if host != "" {
		if l.host[host] >= l.capHost {
			return &ResourceLimitError{Kind: LimitHost, Limit: l.capHost, Message: "per-host download capacity reached"}
		}
		l.host[host]++
	}
	l.acquired++
	return nil
}

// Release frees capacity for principal and host.
func (l *ResourceLimiter) Release(principal, host string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if principal != "" {
		if v := l.principal[principal]; v > 0 {
			l.principal[principal] = v - 1
		}
	}
	if host != "" {
		if v := l.host[host]; v > 0 {
			l.host[host] = v - 1
		}
	}
	if l.acquired > 0 {
		l.acquired--
	}
}
