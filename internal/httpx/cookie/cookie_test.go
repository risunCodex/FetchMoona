package cookie

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParse_JSON(t *testing.T) {
	input := `[{"name":"session","value":"abc123","domain":".example.com","path":"/","secure":true}]`
	cookies, err := Parse(input)
	require.NoError(t, err)
	assert.Len(t, cookies, 1)
	assert.Equal(t, "session", cookies[0].Name)
	assert.Equal(t, "abc123", cookies[0].Value)
	assert.Equal(t, ".example.com", cookies[0].Domain)
	assert.True(t, cookies[0].Secure)
}

func TestParse_Netscape(t *testing.T) {
	input := ".example.com\tTRUE\t/\tTRUE\t1735689600\tsession\tabc123\n.example.com\tTRUE\t/\tFALSE\t0\tother\tval"
	cookies, err := Parse(input)
	require.NoError(t, err)
	assert.Len(t, cookies, 2)
	assert.Equal(t, "session", cookies[0].Name)
	assert.Equal(t, "abc123", cookies[0].Value)
	assert.True(t, cookies[0].Secure)
	assert.NotNil(t, cookies[0].Expires)
}

func TestParse_RawHeader(t *testing.T) {
	input := "session=abc123; token=xyz789; lang=en"
	cookies, err := Parse(input)
	require.NoError(t, err)
	assert.Len(t, cookies, 3)
	assert.Equal(t, "session", cookies[0].Name)
	assert.Equal(t, "abc123", cookies[0].Value)
	assert.Equal(t, "token", cookies[1].Name)
}

func TestParse_Empty(t *testing.T) {
	_, err := Parse("")
	assert.Error(t, err)
}

func TestToNetscape(t *testing.T) {
	cookies := []Cookie{{Name: "x", Value: "y", Domain: ".test.com", Path: "/", Secure: true}}
	result := ToNetscape(cookies)
	assert.Contains(t, result, ".test.com")
	assert.Contains(t, result, "TRUE")
	assert.Contains(t, result, "x\ty")
}

func TestToRawHeader(t *testing.T) {
	cookies := []Cookie{{Name: "a", Value: "1"}, {Name: "b", Value: "2"}}
	assert.Equal(t, "a=1; b=2", ToRawHeader(cookies))
}

func TestFilterByDomain(t *testing.T) {
	cookies := []Cookie{
		{Name: "a", Value: "1", Domain: ".example.com"},
		{Name: "b", Value: "2", Domain: ".other.com"},
		{Name: "c", Value: "3", Domain: "sub.example.com"},
	}
	filtered := FilterByDomain(cookies, "sub.example.com")
	assert.Len(t, filtered, 2) // .example.com matches sub.example.com
}

func TestPool_AddAndGet(t *testing.T) {
	pool := NewPool()
	id, err := pool.Add("instagram.com", "session=abc; token=xyz")
	require.NoError(t, err)
	assert.NotEmpty(t, id)

	acc, ok := pool.Get("instagram.com")
	assert.True(t, ok)
	assert.Equal(t, id, acc.ID)
	assert.Equal(t, "session=abc; token=xyz", acc.RawHeader)
}

func TestPool_GetLRU(t *testing.T) {
	pool := NewPool()
	id1, _ := pool.Add("fb.com", "a=1")
	time.Sleep(10 * time.Millisecond)
	_, _ = pool.Add("fb.com", "b=2")

	// First get should return id1 (older LastUsed = LRU)
	acc, ok := pool.Get("fb.com")
	assert.True(t, ok)
	assert.Equal(t, id1, acc.ID)
}

func TestPool_HealthTracking(t *testing.T) {
	pool := NewPool()
	id1, _ := pool.Add("fb.com", "a=1")
	id2, _ := pool.Add("fb.com", "b=2")

	// Fail id1 multiple times
	pool.RecordFailure(id1)
	pool.RecordFailure(id1)
	pool.RecordSuccess(id2)

	// Should prefer id2 (lower failure rate)
	acc, _ := pool.Get("fb.com")
	assert.Equal(t, id2, acc.ID)
}

func TestPool_Remove(t *testing.T) {
	pool := NewPool()
	id, _ := pool.Add("test.com", "x=1")
	assert.True(t, pool.Remove(id))
	_, ok := pool.Get("test.com")
	assert.False(t, ok)
}

func TestPool_List(t *testing.T) {
	pool := NewPool()
	pool.Add("a.com", "x=1")
	pool.Add("b.com", "y=2")
	list := pool.List()
	assert.Len(t, list, 2)
}

func TestPool_GetNotFound(t *testing.T) {
	pool := NewPool()
	_, ok := pool.Get("nonexistent.com")
	assert.False(t, ok)
}
