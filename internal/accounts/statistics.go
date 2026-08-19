package accounts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

// StatEventType is the type of site statistic event.
type StatEventType string

const (
	StatVisitor    StatEventType = "visitor"
	StatExtraction StatEventType = "extraction"
	StatDownload   StatEventType = "download"
	StatRequest    StatEventType = "request"
)

// ClientType classifies the HTTP client from User-Agent.
type ClientType string

const (
	ClientCurl           ClientType = "curl"
	ClientPython         ClientType = "python"
	ClientGoHTTP         ClientType = "go_http"
	ClientNodeFetch      ClientType = "node_fetch"
	ClientBrowserDesktop ClientType = "browser_desktop"
	ClientBrowserPhone   ClientType = "browser_phone"
	ClientBot            ClientType = "bot"
	ClientUnknown        ClientType = "unknown"
)

// StatRecord is one row to insert into site_statistics.
type StatRecord struct {
	EventType    StatEventType
	IP           string
	UserAgent    string
	TLSVersion   string
	HTTPVersion  string
	Method       string
	Route        string
	StatusCode   int
	Platform     string
	ErrorCode    string
	ErrorReason  string
	ResponseMs   int
	Channel      string // web | api | telegram
}

// StatFlusher batches stat records and flushes them to PostgreSQL periodically.
// This prevents per-request DB writes from becoming a bottleneck under spike.
type StatFlusher struct {
	store      *Store
	interval   time.Duration
	batchSize  int
	capacity   int

	mu       sync.Mutex
	buffer   []StatRecord
	closed   bool
	stopCh   chan struct{}
}

// StatFlusherConfig configures the async stat flusher.
type StatFlusherConfig struct {
	Interval  time.Duration
	BatchSize int
	Capacity  int
}

func (c StatFlusherConfig) withDefaults() StatFlusherConfig {
	if c.Interval <= 0 {
		c.Interval = 5 * time.Second
	}
	if c.BatchSize <= 0 {
		c.BatchSize = 200
	}
	if c.Capacity <= 0 {
		c.Capacity = 10000
	}
	return c
}

// NewStatFlusher creates a bounded async stat flusher.
func NewStatFlusher(store *Store, cfg StatFlusherConfig) *StatFlusher {
	resolved := cfg.withDefaults()
	return &StatFlusher{
		store:     store,
		interval:  resolved.Interval,
		batchSize: resolved.BatchSize,
		capacity:  resolved.Capacity,
		buffer:    make([]StatRecord, 0, resolved.BatchSize),
		stopCh:    make(chan struct{}),
	}
}

// Record enqueues a stat record. If the buffer is full, the record is dropped
// (non-blocking, never stalls the request path).
func (f *StatFlusher) Record(rec StatRecord) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || len(f.buffer) >= f.capacity {
		return // drop under pressure — never block
	}
	f.buffer = append(f.buffer, rec)
}

// Start begins the periodic flush loop until ctx is cancelled.
func (f *StatFlusher) Start(ctx context.Context) {
	if f == nil {
		return
	}
	ticker := time.NewTicker(f.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			f.flush(context.Background())
			return
		case <-ticker.C:
			f.flush(ctx)
		}
	}
}

// Close stops the flusher and writes remaining records.
func (f *StatFlusher) Close(ctx context.Context) {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	f.flush(ctx)
}

func (f *StatFlusher) flush(ctx context.Context) {
	f.mu.Lock()
	if len(f.buffer) == 0 {
		f.mu.Unlock()
		return
	}
	batch := f.buffer
	f.buffer = make([]StatRecord, 0, f.batchSize)
	f.mu.Unlock()

	if f.store == nil || f.store.pool == nil {
		return
	}

	// Batch insert in chunks to avoid huge single statements
	for i := 0; i < len(batch); i += f.batchSize {
		end := i + f.batchSize
		if end > len(batch) {
			end = len(batch)
		}
		chunk := batch[i:end]
		f.insertBatch(ctx, chunk)
	}
}

func (f *StatFlusher) insertBatch(ctx context.Context, records []StatRecord) {
	// Deduplicate visitor records by IP prefix: one visitor per IP per UTC day.
	// The unique index idx_stats_visitor_dedup enforces this; pre-filter avoids
	// batch INSERT failure that would lose all events in the batch.
	today := time.Now().UTC().Truncate(24 * time.Hour)
	seen := map[string]bool{}
	filtered := make([]StatRecord, 0, len(records))
	for _, rec := range records {
		if rec.EventType == StatVisitor {
			key := extractIPPrefix(rec.IP)
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		filtered = append(filtered, rec)
	}
	if len(filtered) == 0 {
		return
	}

	// Build multi-row INSERT
	query := `INSERT INTO site_statistics
		(event_type, ip_prefix, user_agent_hash, client_type, tls_version, http_version,
		 method, route, status_code, platform, error_code, error_reason, response_ms, channel)
		VALUES `
	args := make([]any, 0, len(filtered)*14)
	for i, rec := range filtered {
		if i > 0 {
			query += ","
		}
		n := i * 14
		query += fmt.Sprintf("($%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d)",
			n+1, n+2, n+3, n+4, n+5, n+6, n+7, n+8, n+9, n+10, n+11, n+12, n+13, n+14)
		args = append(args,
			rec.EventType, extractIPPrefix(rec.IP), hashUA(rec.UserAgent),
			classifyClient(rec.UserAgent), rec.TLSVersion, rec.HTTPVersion,
			rec.Method, rec.Route, rec.StatusCode, rec.Platform,
			rec.ErrorCode, rec.ErrorReason, rec.ResponseMs, rec.Channel,
		)
	}

	if _, err := f.store.pool.Exec(ctx, query, args...); err != nil {
		fmt.Printf("stats: raw insert failed (non-fatal): %v\n", err)
	}

	// Aggregate into daily rollup (single batched UPSERT)
	type rollupKey struct {
		EventType  string
		ClientType string
		Channel    string
	}
	rollup := map[rollupKey]struct{ count, errors int }{}
	for _, rec := range filtered {
		key := rollupKey{string(rec.EventType), string(classifyClient(rec.UserAgent)), rec.Channel}
		val := rollup[key]
		val.count++
		if rec.StatusCode >= 400 {
			val.errors++
		}
		rollup[key] = val
	}
	for key, val := range rollup {
		if _, err := f.store.pool.Exec(ctx, `
			INSERT INTO site_stats_daily (day, event_type, client_type, channel, count, error_count)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (day, event_type, client_type, channel)
			DO UPDATE SET count = site_stats_daily.count + EXCLUDED.count,
			              error_count = site_stats_daily.error_count + EXCLUDED.error_count
		`, today, key.EventType, key.ClientType, key.Channel, val.count, val.errors); err != nil {
			break // non-fatal
		}
	}
}

// ──────────────────────────────────────────────
// Query methods (read from daily rollup for speed)
// ──────────────────────────────────────────────

// SiteStats is the aggregated statistics returned to the homepage.
type SiteStats struct {
	VisitorsToday     int `json:"visitorsToday"`
	VisitorsTotal     int `json:"visitorsTotal"`
	ExtractionsToday  int `json:"extractionsToday"`
	ExtractionsTotal  int `json:"extractionsTotal"`
	DownloadsToday    int `json:"downloadsToday"`
	DownloadsTotal    int `json:"downloadsTotal"`
	RequestsToday     int `json:"requestsToday"`
	RequestsTotal     int `json:"requestsTotal"`
	ErrorsToday       int `json:"errorsToday"`
	ErrorsTotal       int `json:"errorsTotal"`
}

// GetSiteStats reads from the daily rollup table for fast homepage queries.
func (s *Store) GetSiteStats(ctx context.Context) (SiteStats, error) {
	if s == nil || s.pool == nil {
		return SiteStats{}, nil
	}

	today := time.Now().UTC().Truncate(24 * time.Hour)
	var stats SiteStats

	err := s.pool.QueryRow(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN event_type = 'visitor' AND day = $1 THEN count ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN event_type = 'visitor' THEN count ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN event_type = 'extraction' AND day = $1 THEN count ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN event_type = 'extraction' THEN count ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN event_type = 'download' AND day = $1 THEN count ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN event_type = 'download' THEN count ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN event_type = 'request' AND day = $1 THEN count ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN event_type = 'request' THEN count ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN day = $1 THEN error_count ELSE 0 END), 0),
			COALESCE(SUM(error_count), 0)
		FROM site_stats_daily
	`, today).Scan(
		&stats.VisitorsToday, &stats.VisitorsTotal,
		&stats.ExtractionsToday, &stats.ExtractionsTotal,
		&stats.DownloadsToday, &stats.DownloadsTotal,
		&stats.RequestsToday, &stats.RequestsTotal,
		&stats.ErrorsToday, &stats.ErrorsTotal,
	)
	if err != nil {
		// Table might not exist yet if migration 0007 hasn't run.
		// Return zeros so the homepage doesn't show "Backend Offline".
		if strings.Contains(err.Error(), "does not exist") || strings.Contains(err.Error(), "42P01") {
			return SiteStats{}, nil
		}
		return SiteStats{}, fmt.Errorf("accounts: get site stats: %w", err)
	}
	return stats, nil
}

// CleanupOldStats deletes raw rows older than retentionDays and aggregates into daily rollup.
func (s *Store) CleanupOldStats(ctx context.Context, retentionDays int) (int64, error) {
	if s == nil || s.pool == nil || retentionDays <= 0 {
		return 0, nil
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays)
	tag, err := s.pool.Exec(ctx, `DELETE FROM site_statistics WHERE occurred_at < $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("accounts: cleanup old stats: %w", err)
	}
	return tag.RowsAffected(), nil
}

// ──────────────────────────────────────────────
// Client fingerprinting
// ──────────────────────────────────────────────

func extractIPPrefix(ip string) string {
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil {
		return ""
	}
	if v4 := parsed.To4(); v4 != nil {
		return fmt.Sprintf("%d.%d.%d.0/24", v4[0], v4[1], v4[2])
	}
	return fmt.Sprintf("%x:%x:%x::/48",
		uint16(parsed[0])<<8|uint16(parsed[1]),
		uint16(parsed[2])<<8|uint16(parsed[3]),
		uint16(parsed[4])<<8|uint16(parsed[5]))
}

func hashUA(ua string) string {
	if ua == "" {
		return ""
	}
	h := sha256.Sum256([]byte(ua))
	return hex.EncodeToString(h[:])
}

func classifyClient(ua string) ClientType {
	uaLower := strings.ToLower(ua)
	switch {
	// Known HTTP clients
	case strings.Contains(uaLower, "curl/") || strings.Contains(uaLower, "wget/") || strings.Contains(uaLower, "httpie"):
		return ClientCurl
	case strings.Contains(uaLower, "python-requests") || strings.Contains(uaLower, "aiohttp") ||
		strings.Contains(uaLower, "urllib3") || strings.Contains(uaLower, "httpx") ||
		strings.Contains(uaLower, "python"):
		return ClientPython
	case strings.Contains(uaLower, "go-http-client") || strings.Contains(uaLower, "fasthttp"):
		return ClientGoHTTP
	case strings.Contains(uaLower, "node-fetch") || strings.Contains(uaLower, "undici") ||
		strings.Contains(uaLower, "axios/") || strings.Contains(uaLower, "got/") ||
		strings.Contains(uaLower, "node/"):
		return ClientNodeFetch
	// Bots
	case strings.Contains(uaLower, "googlebot") || strings.Contains(uaLower, "bingbot") ||
		strings.Contains(uaLower, "slurp") || strings.Contains(uaLower, "duckduckbot") ||
		strings.Contains(uaLower, "baiduspider") || strings.Contains(uaLower, "yandexbot") ||
		strings.Contains(uaLower, "bot") || strings.Contains(uaLower, "crawler") ||
		strings.Contains(uaLower, "spider"):
		return ClientBot
	// Mobile browsers
	case strings.Contains(uaLower, "mobile") || strings.Contains(uaLower, "android") ||
		strings.Contains(uaLower, "iphone") || strings.Contains(uaLower, "ipad"):
		return ClientBrowserPhone
	// Desktop browsers
	case strings.Contains(uaLower, "mozilla/") || strings.Contains(uaLower, "chrome/") ||
		strings.Contains(uaLower, "safari/") || strings.Contains(uaLower, "firefox/") ||
		strings.Contains(uaLower, "edg/"):
		return ClientBrowserDesktop
	default:
		return ClientUnknown
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
