package extract

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	runtime "fetchmoona/internal/runtime"
)

type Cache interface {
	Get(key string) (*Result, bool, error)
	Set(key string, value *Result) error
}

type CacheStats struct {
	Entries   int
	BytesUsed int64
}

type FileCache struct {
	dir         string
	ttl         time.Duration
	cleanupTTL  time.Duration
	mu          sync.Mutex
	lastCleanup time.Time
	stop        chan struct{}
	stopped     sync.Once
	// In-memory LRU layer to avoid disk I/O for hot entries.
	memMu      sync.RWMutex
	memEntries map[string]*memCacheNode
	memHead    *memCacheNode // most recently used
	memTail    *memCacheNode // least recently used
	memCap     int
}

type memCacheNode struct {
	key       string
	entry     cacheEntry
	prev, next *memCacheNode
}

type cacheEntry struct {
	ExpiresAt time.Time `json:"expires_at"`
	Result    *Result   `json:"result"`
}

var ephemeralQueryHints = []string{"token", "sig", "signature", "expires", "expire", "exp", "auth", "acctoken", "download_filename"}

func NewFileCache(dir string, ttl time.Duration) (*FileCache, error) {
	if ttl <= 0 {
		return nil, fmt.Errorf("cache ttl must be greater than zero")
	}
	if strings.TrimSpace(dir) == "" {
		dir = runtime.Subdir("cache")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create cache dir: %w", err)
	}
	cache := &FileCache{
		dir:        dir,
		ttl:        ttl,
		cleanupTTL: time.Minute,
		stop:       make(chan struct{}),
		memEntries: make(map[string]*memCacheNode),
		memCap:     256,
	}
	go cache.startCleanupLoop()
	return cache, nil
}

func CacheKey(rawURL string, opts ExtractOptions) string {
	hash := sha256.Sum256([]byte(rawURL + "\n" + opts.CookieHeader + "\n" + fmt.Sprintf("%t", opts.UseAuth)))
	return hex.EncodeToString(hash[:])
}

func (c *FileCache) Get(key string) (*Result, bool, error) {
	if c == nil {
		return nil, false, nil
	}
	// Try in-memory LRU first.
	if result, ok := c.memGet(key); ok {
		return result, true, nil
	}
	// Fall through to disk.
	path := c.entryPath(key)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read cache entry: %w", err)
	}
	var entry cacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		_ = os.Remove(path)
		return nil, false, fmt.Errorf("decode cache entry: %w", err)
	}
	if time.Now().After(entry.ExpiresAt) || entry.Result == nil {
		_ = os.Remove(path)
		return nil, false, nil
	}
	// Promote to in-memory LRU on disk hit.
	c.memSet(key, entry)
	return entry.Result, true, nil
}

func (c *FileCache) Set(key string, value *Result) error {
	if c == nil || value == nil {
		return nil
	}
	entry := cacheEntry{ExpiresAt: time.Now().Add(cacheTTLForResult(c.ttl, value)), Result: value}
	// Store in memory LRU.
	c.memSet(key, entry)
	// Persist to disk.
	data, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("encode cache entry: %w", err)
	}
	tmp, err := os.CreateTemp(c.dir, key+"-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp cache entry: %w", err)
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("write cache entry: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close cache entry: %w", err)
	}
	if err := os.Rename(tmp.Name(), c.entryPath(key)); err != nil {
		return fmt.Errorf("commit cache entry: %w", err)
	}
	return nil
}

func (c *FileCache) entryPath(key string) string {
	return filepath.Join(c.dir, key+".json")
}

func (c *FileCache) cleanupExpired() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.lastCleanup) < c.cleanupTTL {
		return nil
	}
	c.lastCleanup = time.Now()
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return err
	}
	now := time.Now()
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(c.dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var decoded cacheEntry
		if err := json.Unmarshal(data, &decoded); err != nil || decoded.Result == nil || now.After(decoded.ExpiresAt) {
			_ = os.Remove(path)
		}
	}
	return nil
}

func (c *FileCache) startCleanupLoop() {
	ticker := time.NewTicker(c.cleanupTTL)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			_ = c.cleanupExpired()
		case <-c.stop:
			return
		}
	}
}

func (c *FileCache) Close() {
	if c == nil {
		return
	}
	c.stopped.Do(func() {
		close(c.stop)
	})
}

func (c *FileCache) Stats() CacheStats {
	if c == nil {
		return CacheStats{}
	}
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return CacheStats{}
	}
	stats := CacheStats{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		stats.Entries++
		stats.BytesUsed += info.Size()
	}
	return stats
}

func cacheTTLForResult(defaultTTL time.Duration, result *Result) time.Duration {
	if defaultTTL <= 0 {
		defaultTTL = time.Minute
	}
	if result == nil || !resultContainsEphemeralURLs(result) {
		return defaultTTL
	}
	ephemeralTTL := 30 * time.Second
	if defaultTTL < ephemeralTTL {
		return defaultTTL
	}
	return ephemeralTTL
}

func resultContainsEphemeralURLs(result *Result) bool {
	if result == nil {
		return false
	}
	for _, item := range result.Media {
		for _, source := range item.Sources {
			if mediaURLLooksEphemeral(source.URL) {
				return true
			}
		}
	}
	return false
}

func mediaURLLooksEphemeral(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	query := parsed.Query()
	for _, key := range ephemeralQueryHints {
		if query.Get(key) != "" {
			return true
		}
	}
	return false
}

// --- In-memory LRU helpers ---

func (c *FileCache) memGet(key string) (*Result, bool) {
	c.memMu.Lock()
	defer c.memMu.Unlock()
	node, ok := c.memEntries[key]
	if !ok {
		return nil, false
	}
	if time.Now().After(node.entry.ExpiresAt) || node.entry.Result == nil {
		c.memRemoveNode(node)
		delete(c.memEntries, key)
		return nil, false
	}
	c.memMoveToFront(node)
	return node.entry.Result, true
}

func (c *FileCache) memSet(key string, entry cacheEntry) {
	c.memMu.Lock()
	defer c.memMu.Unlock()
	if node, ok := c.memEntries[key]; ok {
		node.entry = entry
		c.memMoveToFront(node)
		return
	}
	node := &memCacheNode{key: key, entry: entry}
	c.memEntries[key] = node
	c.memPushFront(node)
	for len(c.memEntries) > c.memCap {
		evict := c.memTail
		if evict == nil {
			break
		}
		c.memRemoveNode(evict)
		delete(c.memEntries, evict.key)
	}
}

func (c *FileCache) memPushFront(node *memCacheNode) {
	node.prev = nil
	node.next = c.memHead
	if c.memHead != nil {
		c.memHead.prev = node
	}
	c.memHead = node
	if c.memTail == nil {
		c.memTail = node
	}
}

func (c *FileCache) memRemoveNode(node *memCacheNode) {
	if node.prev != nil {
		node.prev.next = node.next
	} else {
		c.memHead = node.next
	}
	if node.next != nil {
		node.next.prev = node.prev
	} else {
		c.memTail = node.prev
	}
	node.prev = nil
	node.next = nil
}

func (c *FileCache) memMoveToFront(node *memCacheNode) {
	if c.memHead == node {
		return
	}
	c.memRemoveNode(node)
	c.memPushFront(node)
}
