// Package cache provides an in-memory LRU cache with TTL for extract results.
package cache

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

// entry holds a cached value with its expiration time and list pointer.
type entry struct {
	key       string
	data      []byte
	expiresAt time.Time
}

// Cache is a thread-safe in-memory LRU cache with TTL eviction.
// Uses container/list for O(1) promote and evict operations.
type Cache struct {
	mu         sync.Mutex
	items      map[string]*list.Element
	order      *list.List // front = most recent, back = least recent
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
		items:      make(map[string]*list.Element, maxEntries),
		order:      list.New(),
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
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.items[key]
	if !ok {
		return nil
	}

	e := elem.Value.(*entry)
	if time.Now().After(e.expiresAt) {
		// Expired — evict.
		c.order.Remove(elem)
		delete(c.items, key)
		return nil
	}

	// Promote to front (most recently used).
	c.order.MoveToFront(elem)

	// Return a copy to prevent data races on the slice.
	data := make([]byte, len(e.data))
	copy(data, e.data)
	return data
}

// Set stores a value in the cache, evicting the oldest entry if at capacity.
func (c *Cache) Set(key string, data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Update existing.
	if elem, ok := c.items[key]; ok {
		e := elem.Value.(*entry)
		e.data = data
		e.expiresAt = time.Now().Add(c.ttl)
		c.order.MoveToFront(elem)
		return
	}

	// Evict LRU (back of list) if at capacity.
	for len(c.items) >= c.maxEntries {
		back := c.order.Back()
		if back == nil {
			break
		}
		evicted := back.Value.(*entry)
		c.order.Remove(back)
		delete(c.items, evicted.key)
	}

	// Insert new entry at front.
	e := &entry{key: key, data: data, expiresAt: time.Now().Add(c.ttl)}
	elem := c.order.PushFront(e)
	c.items[key] = elem
}

// Evict removes a specific key from the cache.
func (c *Cache) Evict(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		c.order.Remove(elem)
		delete(c.items, key)
	}
}
