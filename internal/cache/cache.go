// Package cache provides an in-memory LRU cache with TTL for extract results.
package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

// entry holds a cached value with its expiration time.
type entry struct {
	data      []byte
	expiresAt time.Time
}

// Cache is a thread-safe in-memory LRU cache with TTL eviction.
type Cache struct {
	mu         sync.RWMutex
	items      map[string]*entry
	order      []string // LRU order: newest at end
	ttl        time.Duration
	maxEntries int
}

// New creates a cache. The dir parameter is reserved for future disk persistence
// but currently unused. Returns error only if maxEntries < 1.
func New(dir string, ttl time.Duration, maxEntries int) (*Cache, error) {
	if maxEntries < 1 {
		maxEntries = 64
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &Cache{
		items:      make(map[string]*entry, maxEntries),
		order:      make([]string, 0, maxEntries),
		ttl:        ttl,
		maxEntries: maxEntries,
	}, nil
}

// Key builds a deterministic cache key from a URL and optional cookie string.
func Key(url, cookie string) string {
	h := sha256.New()
	h.Write([]byte(url))
	if cookie != "" {
		h.Write([]byte("|"))
		h.Write([]byte(cookie))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// Get retrieves a cached value by key. Returns nil if not found or expired.
func (c *Cache) Get(key string) []byte {
	c.mu.RLock()
	e, ok := c.items[key]
	if !ok {
		c.mu.RUnlock()
		return nil
	}
	if time.Now().After(e.expiresAt) {
		c.mu.RUnlock()
		c.mu.Lock()
		// Re-check under write lock (may have been evicted already).
		if _, still := c.items[key]; still {
			delete(c.items, key)
			c.removeOrder(key)
		}
		c.mu.Unlock()
		return nil
	}
	// Copy data while holding the read lock to prevent data race.
	data := make([]byte, len(e.data))
	copy(data, e.data)
	c.mu.RUnlock()

	// Promote to most-recently-used.
	c.mu.Lock()
	if _, still := c.items[key]; still {
		c.removeOrder(key)
		c.order = append(c.order, key)
	}
	c.mu.Unlock()

	return data
}

// Set stores a value in the cache, evicting the oldest entry if at capacity.
func (c *Cache) Set(key string, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Update existing.
	if _, ok := c.items[key]; ok {
		c.items[key] = &entry{data: data, expiresAt: time.Now().Add(c.ttl)}
		c.removeOrder(key)
		c.order = append(c.order, key)
		return
	}

	// Evict LRU if at capacity.
	for len(c.items) >= c.maxEntries && len(c.order) > 0 {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.items, oldest)
	}

	// Compact the order slice if the underlying array is much larger than needed.
	if cap(c.order) > len(c.order)*4 && cap(c.order) > 100 {
		newOrder := make([]string, len(c.order))
		copy(newOrder, c.order)
		c.order = newOrder
	}

	c.items[key] = &entry{data: data, expiresAt: time.Now().Add(c.ttl)}
	c.order = append(c.order, key)
}

// Evict removes a specific key from the cache.
func (c *Cache) Evict(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.items, key)
	c.removeOrder(key)
}

// removeOrder removes a key from the LRU order slice. Must be called with lock held.
func (c *Cache) removeOrder(key string) {
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			return
		}
	}
}
