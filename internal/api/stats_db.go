package api

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// HybridStatsStore wraps statsStore with a DB flush layer.
// Events are buffered in-memory and flushed to Postgres every 10 seconds.
// On DB failure the pending delta is re-buffered so no counts are lost.
type HybridStatsStore struct {
	*statsStore

	db     *pgxpool.Pool
	logger *slog.Logger

	mu        sync.Mutex
	pending   map[string]int64 // "<date>:<metric>" or "total:<metric>" -> delta
	closeOnce sync.Once

	stop chan struct{}
	done chan struct{}
}

// NewHybridStatsStore creates a HybridStatsStore and starts the background flush worker.
func NewHybridStatsStore(db *pgxpool.Pool, logger *slog.Logger) *HybridStatsStore {
	if logger == nil {
		logger = slog.Default()
	}
	h := &HybridStatsStore{
		statsStore: newStatsStore(),
		db:         db,
		logger:     logger,
		pending:    make(map[string]int64),
		stop:       make(chan struct{}),
		done:       make(chan struct{}),
	}
	go h.flushWorker()
	return h
}

func (h *HybridStatsStore) buffer(date, metric string, delta int64) {
	h.mu.Lock()
	h.pending[date+":"+metric] += delta
	h.mu.Unlock()
}

func (h *HybridStatsStore) recordVisit(visitorKey string) {
	key := strings.TrimSpace(visitorKey)
	if key == "" {
		key = "anonymous"
	}
	// Capture total before and after to detect a new unique visitor.
	h.statsStore.mu.Lock()
	before := h.statsStore.visitorsTotal
	h.statsStore.mu.Unlock()

	h.statsStore.recordVisit(visitorKey)

	h.statsStore.mu.Lock()
	after := h.statsStore.visitorsTotal
	date := h.statsStore.currentDate
	h.statsStore.mu.Unlock()

	if after > before {
		h.buffer(date, "visitors_today", 1)
		h.buffer("total", "visitors_total", 1)
	}
}

func (h *HybridStatsStore) recordExtraction(amount int64) {
	if amount <= 0 {
		amount = 1
	}
	h.statsStore.recordExtraction(amount)
	h.statsStore.mu.Lock()
	date := h.statsStore.currentDate
	h.statsStore.mu.Unlock()
	h.buffer(date, "extractions_today", amount)
	h.buffer("total", "extractions_total", amount)
}

func (h *HybridStatsStore) recordDownload(amount int64) {
	if amount <= 0 {
		amount = 1
	}
	h.statsStore.recordDownload(amount)
	h.statsStore.mu.Lock()
	date := h.statsStore.currentDate
	h.statsStore.mu.Unlock()
	h.buffer(date, "downloads_today", amount)
	h.buffer("total", "downloads_total", amount)
}

func (h *HybridStatsStore) flushWorker() {
	defer close(h.done)
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			h.flush()
		case <-h.stop:
			h.flush()
			return
		}
	}
}

func (h *HybridStatsStore) flush() {
	h.mu.Lock()
	if len(h.pending) == 0 {
		h.mu.Unlock()
		return
	}
	snapshot := h.pending
	h.pending = make(map[string]int64)
	h.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := h.upsertBatch(ctx, snapshot); err != nil {
		h.logger.Warn("stats_flush_failed", "error", err, "metrics", len(snapshot))
		// Re-buffer so counts are not lost.
		h.mu.Lock()
		for k, v := range snapshot {
			h.pending[k] += v
		}
		h.mu.Unlock()
	}
}

// upsertBatch writes all pending deltas in a single transaction.
// Key format: "<date>:<metric>" or "total:<metric>" (date sentinel = "0001-01-01").
func (h *HybridStatsStore) upsertBatch(ctx context.Context, batch map[string]int64) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	for key, delta := range batch {
		if delta == 0 {
			continue
		}
		sep := strings.IndexByte(key, ':')
		if sep < 0 {
			continue
		}
		dateStr := key[:sep]
		metric := key[sep+1:]

		date := dateStr
		if dateStr == "total" {
			date = "0001-01-01" // sentinel for all-time totals
		}

		_, err := tx.Exec(ctx, `
			insert into public.system_stats (date, metric, value)
			values ($1, $2, $3)
			on conflict (date, metric) do update
			  set value = system_stats.value + excluded.value`,
			date, metric, delta,
		)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// Close flushes remaining data and stops the background worker.
// Safe to call multiple times.
func (h *HybridStatsStore) Close() {
	h.closeOnce.Do(func() {
		close(h.stop)
		<-h.done
	})
}
