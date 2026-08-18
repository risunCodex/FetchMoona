// Package cache provides an in-memory LRU cache with TTL for extract results.
package downloader

import (
	"container/list"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Extract profile constants.
const (
	ProfileNative   = "risuncode.native"
	ProfileExternal = "external.dlp"
)

// Result holds extracted media metadata from a platform
type Result struct {
	Platform       string `json:"platform"`
	ContentType    string `json:"type"`
	ExtractProfile string `json:"extract_profile"`
	// SourceURL is the page URL the resolver extracted (e.g. facebook share link).
	// Download/probe use it as outbound CDN Referer — no per-CDN host map.
	SourceURL  string      `json:"source_url,omitempty"`
	PostID     string      `json:"post_id,omitempty"`
	AuthorID   string      `json:"author_id,omitempty"`
	Title      string      `json:"title,omitempty"`
	Author     string      `json:"author,omitempty"`
	Thumbnail  string      `json:"thumbnail,omitempty"`
	Duration   float64     `json:"duration,omitempty"`
	Media      []MediaItem `json:"media"`
	Engagement Engagement  `json:"stats,omitempty"`
	// CacheHit is transport-local state. It is never serialized or returned by
	// extract APIs, but lets downstream delivery evict stale signed CDN URLs.
	CacheHit bool `json:"-"`
}

// MediaItem represents a single downloadable media file
type MediaItem struct {
	Quality    string `json:"quality"`
	URL        string `json:"url"`
	AudioURL   string `json:"audio_url,omitempty"`
	Ext        string `json:"ext"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	FileSize   int64  `json:"file_size,omitempty"`
	Filename   string `json:"filename,omitempty"`
	NeedsMerge bool   `json:"needs_merge,omitempty"`
}

// Engagement holds social stats
type Engagement struct {
	Views    *int64 `json:"views,omitempty"`
	Likes    *int64 `json:"likes,omitempty"`
	Comments *int64 `json:"comments,omitempty"`
	Shares   *int64 `json:"shares,omitempty"`
}

// Extractor is the interface all platform extractors must implement
type Extractor interface {
	Platform() string
	CanHandle(url string) bool
	Extract(ctx context.Context, url string) (*Result, error)
}

// Int64Ptr is a helper to create *int64 from int64
func Int64Ptr(v int64) *int64 {
	return &v
}

// ParseRegexInt64 extracts the first capture group as *int64, or nil if not found/invalid.
func ParseRegexInt64(re *regexp.Regexp, body string) *int64 {
	if m := re.FindStringSubmatch(body); len(m) >= 2 {
		if v, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			return Int64Ptr(v)
		}
	}
	return nil
}

// ErrorKind classifies extraction errors for API responses
type ErrorKind string

const (
	KindAuthRequired ErrorKind = "auth_required"
	KindNoMedia      ErrorKind = "no_media"
	KindUnsupported  ErrorKind = "unsupported_platform"
	KindUpstream     ErrorKind = "upstream_error"
	KindTimeout      ErrorKind = "timeout"
	KindBadRequest   ErrorKind = "bad_request"
)

// ExtractError is a typed error with a Kind for client classification
type ExtractError struct {
	Kind    ErrorKind
	Message string
	Err     error
}

func (e *ExtractError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Kind, e.Message, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Kind, e.Message)
}

func (e *ExtractError) Unwrap() error {
	return e.Err
}

// Helper constructors

func AuthRequired() error {
	return &ExtractError{Kind: KindAuthRequired, Message: "authentication required"}
}

func NoMedia() error {
	return &ExtractError{Kind: KindNoMedia, Message: "no media found"}
}

func Unsupported(url string) error {
	return &ExtractError{Kind: KindUnsupported, Message: fmt.Sprintf("no extractor for URL: %s", url)}
}

func Upstream(msg string, err error) error {
	return &ExtractError{Kind: KindUpstream, Message: msg, Err: err}
}

func Timeout(msg string) error {
	return &ExtractError{Kind: KindTimeout, Message: msg}
}

func BadRequest(msg string) error {
	return &ExtractError{Kind: KindBadRequest, Message: msg}
}

// Registry holds all registered extractors and dispatches URLs
type Registry struct {
	extractors []Extractor
	timeout    time.Duration
}

// NewRegistry creates a registry with the given extractors and default timeout
func NewRegistry(timeout time.Duration, extractors ...Extractor) *Registry {
	return &Registry{
		extractors: extractors,
		timeout:    timeout,
	}
}

// Len returns the number of registered extractors.
func (r *Registry) Len() int {
	return len(r.extractors)
}

// Detect finds the first extractor that can handle the URL
func (r *Registry) Detect(url string) (Extractor, bool) {
	for _, ext := range r.extractors {
		if ext.CanHandle(url) {
			return ext, true
		}
	}
	return nil, false
}

// shouldContinue reports whether a per-extractor error allows the registry to try
// the next matching extractor. Parent cancellation always stops. Only
// deterministic input/format errors (bad_request, unsupported) are terminal;
// no_media/auth_required/upstream/timeout are recoverable by a later extractor
// (yt-dlp may resolve content a native parser missed).
func shouldContinue(err error, parentCtx context.Context) bool {
	if parentCtx.Err() != nil {
		return false
	}
	var ee *ExtractError
	if errors.As(err, &ee) {
		switch ee.Kind {
		case KindBadRequest, KindUnsupported:
			// Deterministic input/format errors are terminal — user input must
			// not trigger an expensive yt-dlp fallback.
			return false
		default:
			// no_media, auth_required, upstream, and timeout are recoverable:
			// a native parser may "miss" content that yt-dlp can still resolve.
			return true
		}
	}
	// Unknown/unwrapped errors are treated as recoverable so a later extractor
	// can attempt recovery (e.g. a panic or unexpected provider failure).
	return true
}

// Extract runs every matching extractor in registration order. Native providers get
// first choice; a later universal provider can recover valid URLs they cannot parse.
func (r *Registry) Extract(ctx context.Context, url string) (*Result, error) {
	var firstErr error
	matched := false
	for _, ext := range r.extractors {
		if !ext.CanHandle(url) {
			continue
		}
		matched = true

		// Fresh budget per extractor so native failure still leaves room for ytdlp.
		extCtx, cancel := context.WithTimeout(ctx, r.timeout)
		result, err := runExtractor(extCtx, ext, url)
		cancel()

		if err == nil && result != nil {
			if result.ExtractProfile == "" {
				result.ExtractProfile = ProfileNative
			}
			if strings.TrimSpace(result.SourceURL) == "" {
				result.SourceURL = strings.TrimSpace(url)
			}
			return result, nil
		}
		if err == nil {
			err = NoMedia()
		}
		if firstErr == nil {
			firstErr = err
		}
		if !shouldContinue(err, ctx) {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, Timeout("extraction timed out")
			}
			return nil, ctx.Err()
		}
	}
	if !matched {
		return nil, Unsupported(url)
	}
	return nil, firstErr
}

func runExtractor(ctx context.Context, ext Extractor, url string) (*Result, error) {
	resultCh := make(chan *Result, 1)
	errCh := make(chan error, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				errCh <- fmt.Errorf("extract: %s extractor panic: %v", ext.Platform(), rec)
			}
		}()
		result, err := ext.Extract(ctx, url)
		if err != nil {
			errCh <- err
			return
		}
		resultCh <- result
	}()
	select {
	case result := <-resultCh:
		return result, nil
	case err := <-errCh:
		return nil, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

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

// NewCache creates an in-memory extraction cache.
func NewCache(ttl time.Duration, maxEntries int) (*Cache, error) {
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
func CacheKey(url, cookie string) string {
	h := fnv.New64a()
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

// CircuitState represents the state of a circuit breaker
type CircuitState int

const (
	CircuitClosed CircuitState = iota
	CircuitOpen
	CircuitHalfOpen
)

// CircuitBreaker implements the circuit breaker pattern to prevent cascade failures
type CircuitBreaker struct {
	mu               sync.RWMutex
	failures         map[string]*platformState
	failureThreshold int           // Number of failures before opening circuit
	successThreshold int           // Number of successes in half-open to close circuit
	timeout          time.Duration // Time to wait before trying half-open
}

type platformState struct {
	state        CircuitState
	failureCount int
	successCount int
	lastFailure  time.Time
	openedAt     time.Time
}

// NewCircuitBreaker creates a new circuit breaker with default configuration
func NewCircuitBreaker() *CircuitBreaker {
	return &CircuitBreaker{
		failures:         make(map[string]*platformState),
		failureThreshold: 5,                // Open circuit after 5 consecutive failures
		successThreshold: 2,                // Close circuit after 2 successes in half-open
		timeout:          30 * time.Second, // Wait 30s before trying half-open
	}
}

// ErrCircuitOpen is returned when the circuit is open and requests are blocked
var ErrCircuitOpen = errors.New("circuit breaker is open")

// Allow checks if a request to the platform should be allowed
func (cb *CircuitBreaker) Allow(platform string) error {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	state, exists := cb.failures[platform]
	if !exists {
		// First request to this platform, initialize as closed
		cb.failures[platform] = &platformState{
			state: CircuitClosed,
		}
		return nil
	}

	switch state.state {
	case CircuitClosed:
		// Circuit is closed, allow request
		return nil

	case CircuitOpen:
		// Check if timeout has elapsed
		if time.Since(state.openedAt) > cb.timeout {
			// Transition to half-open
			state.state = CircuitHalfOpen
			state.successCount = 0
			return nil
		}
		// Still in timeout period, block request
		return ErrCircuitOpen

	case CircuitHalfOpen:
		// Allow limited requests in half-open state
		return nil
	}

	return nil
}

// RecordSuccess records a successful request to the platform
func (cb *CircuitBreaker) RecordSuccess(platform string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	state, exists := cb.failures[platform]
	if !exists {
		cb.failures[platform] = &platformState{
			state:        CircuitClosed,
			failureCount: 0,
		}
		return
	}

	switch state.state {
	case CircuitHalfOpen:
		state.successCount++
		if state.successCount >= cb.successThreshold {
			// Enough successes, close the circuit
			state.state = CircuitClosed
			state.failureCount = 0
			state.successCount = 0
		}

	case CircuitClosed:
		// Reset failure count on success
		state.failureCount = 0

	case CircuitOpen:
		// Should not happen, but handle gracefully
		state.state = CircuitClosed
		state.failureCount = 0
	}
}

// RecordFailure records a failed request to the platform.
// Callers should prefer RecordFailureKind to avoid counting request/input errors.
func (cb *CircuitBreaker) RecordFailure(platform string) {
	cb.recordFailure(platform)
}

// RecordFailureKind records a failure only when the error kind is a genuine
// upstream or infrastructure issue. Client-side errors (bad_request,
// unsupported_platform, no_media) are NOT counted toward opening the circuit.
func (cb *CircuitBreaker) RecordFailureKind(platform string, kind ErrorKind) {
	switch kind {
	case KindBadRequest, KindUnsupported, KindNoMedia:
		return // user/input errors — do not count
	}
	cb.recordFailure(platform)
}

func (cb *CircuitBreaker) recordFailure(platform string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	state, exists := cb.failures[platform]
	if !exists {
		cb.failures[platform] = &platformState{
			state:        CircuitClosed,
			failureCount: 1,
			lastFailure:  time.Now(),
		}
		return
	}

	state.failureCount++
	state.lastFailure = time.Now()

	switch state.state {
	case CircuitClosed:
		if state.failureCount >= cb.failureThreshold {
			// Too many failures, open the circuit
			state.state = CircuitOpen
			state.openedAt = time.Now()
		}

	case CircuitHalfOpen:
		// Any failure in half-open immediately reopens the circuit
		state.state = CircuitOpen
		state.openedAt = time.Now()
		state.successCount = 0
	}
}

// GetState returns the current state of a platform's circuit
func (cb *CircuitBreaker) GetState(platform string) CircuitState {
	cb.mu.RLock()
	defer cb.mu.RUnlock()

	state, exists := cb.failures[platform]
	if !exists {
		return CircuitClosed
	}

	// Check if open circuit should transition to half-open
	if state.state == CircuitOpen && time.Since(state.openedAt) > cb.timeout {
		return CircuitHalfOpen
	}

	return state.state
}

// Reset manually resets a platform's circuit breaker
func (cb *CircuitBreaker) Reset(platform string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	if state, exists := cb.failures[platform]; exists {
		state.state = CircuitClosed
		state.failureCount = 0
		state.successCount = 0
	}
}

// ResetAll resets all circuit breakers
func (cb *CircuitBreaker) ResetAll() {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	for _, state := range cb.failures {
		state.state = CircuitClosed
		state.failureCount = 0
		state.successCount = 0
	}
}
