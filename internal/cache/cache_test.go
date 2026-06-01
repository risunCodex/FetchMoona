package cache

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNew_CapAndTTLCapping(t *testing.T) {
	// maxEntries < 1 → defaults to 64
	c, err := New("", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, 64, c.maxEntries)
	assert.Equal(t, 5*time.Minute, c.ttl)
}

func TestGet_EmptyCache(t *testing.T) {
	c, _ := New("", time.Minute, 10)
	assert.Nil(t, c.Get("missing"))
}

func TestSetAndGet(t *testing.T) {
	c, _ := New("", time.Minute, 10)
	c.Set("k", []byte("hello"))
	got := c.Get("k")
	assert.Equal(t, []byte("hello"), got)
}

func TestSetOverwrites(t *testing.T) {
	c, _ := New("", time.Minute, 10)
	c.Set("k", []byte("v1"))
	c.Set("k", []byte("v2"))
	assert.Equal(t, []byte("v2"), c.Get("k"))
}

func TestSetGetCopy(t *testing.T) {
	// Returned data should be a copy — mutating it must not affect cache.
	c, _ := New("", time.Minute, 10)
	c.Set("k", []byte("abc"))
	data := c.Get("k")
	data[0] = 'X'
	assert.Equal(t, []byte("abc"), c.Get("k"))
}

func TestTTL_Expiry(t *testing.T) {
	c, _ := New("", 5*time.Millisecond, 10)
	c.Set("k", []byte("data"))
	// Before expiry.
	assert.Equal(t, []byte("data"), c.Get("k"))
	// After expiry.
	time.Sleep(10 * time.Millisecond)
	assert.Nil(t, c.Get("k"))
}

func TestLRU_Eviction(t *testing.T) {
	c, _ := New("", time.Minute, 3)
	c.Set("a", []byte("1"))
	c.Set("b", []byte("2"))
	c.Set("c", []byte("3"))
	// Cache full — adding "d" should evict "a" (LRU).
	c.Set("d", []byte("4"))
	assert.Nil(t, c.Get("a"))
	assert.Equal(t, []byte("2"), c.Get("b"))
	assert.Equal(t, []byte("3"), c.Get("c"))
	assert.Equal(t, []byte("4"), c.Get("d"))
}

func TestLRU_PromoteToMRU(t *testing.T) {
	c, _ := New("", time.Minute, 3)
	c.Set("a", []byte("1"))
	c.Set("b", []byte("2"))
	c.Set("c", []byte("3"))
	// Access "a" → moves to front.
	assert.Equal(t, []byte("1"), c.Get("a"))
	// Adding "d" should evict "b" (now the LRU).
	c.Set("d", []byte("4"))
	assert.Equal(t, []byte("1"), c.Get("a"))
	assert.Nil(t, c.Get("b"))
	assert.Equal(t, []byte("3"), c.Get("c"))
	assert.Equal(t, []byte("4"), c.Get("d"))
}

func TestEvict(t *testing.T) {
	c, _ := New("", time.Minute, 10)
	c.Set("a", []byte("1"))
	c.Set("b", []byte("2"))
	c.Evict("a")
	assert.Nil(t, c.Get("a"))
	assert.Equal(t, []byte("2"), c.Get("b"))
	// Evicting non-existent key is a no-op.
	c.Evict("nonexistent")
}

func TestKey_Deterministic(t *testing.T) {
	k1 := Key("https://example.com", "")
	k2 := Key("https://example.com", "")
	assert.Equal(t, k1, k2)
	// Cookie changes the key.
	k3 := Key("https://example.com", "session=abc")
	assert.NotEqual(t, k1, k3)
}

func TestKey_Length(t *testing.T) {
	k := Key("https://example.com", "")
	assert.Len(t, k, 16)
}

func TestConcurrentGetSet(t *testing.T) {
	c, _ := New("", time.Minute, 100)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			c.Set("k", []byte("v"))
		}(i)
		go func(i int) {
			defer wg.Done()
			_ = c.Get("k")
		}(i)
	}
	wg.Wait()
}

func TestEvictNonExistent(t *testing.T) {
	c, _ := New("", time.Minute, 10)
	// Should not panic.
	c.Evict("does-not-exist")
}

func TestGet_ReturnsNilOnNilData(t *testing.T) {
	c, _ := New("", time.Minute, 10)
	c.Set("k", nil)
	got := c.Get("k")
	// Cache returns a copy of []byte{}, which is non-nil but empty.
	assert.Empty(t, got)
	assert.Len(t, got, 0)
}

func TestSetEmptyKey(t *testing.T) {
	c, _ := New("", time.Minute, 10)
	c.Set("", []byte("empty"))
	assert.Equal(t, []byte("empty"), c.Get(""))
}
