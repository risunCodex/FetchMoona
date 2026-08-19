package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

// Run binds the HTTP listener, starts Telegram only after the listener is
// accepting connections, and drains every owned resource on shutdown.
func (s *Server) Run(ctx context.Context) error {
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	listener, err := net.Listen("tcp", s.cfg.Addr())
	if err != nil {
		_ = s.close(context.Background())
		return fmt.Errorf("server: listen on %s: %w", s.cfg.Addr(), err)
	}

	errCh := make(chan error, 2)
	go func() {
		if serveErr := s.http.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- fmt.Errorf("server: serve: %w", serveErr)
		}
	}()
	go s.maintenanceLoop(runCtx)
	if s.store != nil && s.store.KeyCoalescer() != nil {
		go s.store.KeyCoalescer().Start(runCtx)
	}
	if s.statFlusher != nil {
		go s.statFlusher.Start(runCtx)
	}
	if s.telegram != nil {
		go func() {
			if telegramErr := s.telegram.Run(runCtx); telegramErr != nil && runCtx.Err() == nil {
				errCh <- fmt.Errorf("server: telegram: %w", telegramErr)
			}
		}()
	}

	s.log.Info("server listening", "address", listener.Addr().String())
	select {
	case <-ctx.Done():
	case runErr := <-errCh:
		shutdownCtx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
		defer cancel()
		_ = s.http.Shutdown(shutdownCtx)
		cancelRun()
		_ = s.close(shutdownCtx)
		return runErr
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
	defer cancel()
	shutdownErr := s.http.Shutdown(shutdownCtx)
	cancelRun()
	closeErr := s.close(shutdownCtx)
	if shutdownErr != nil {
		return fmt.Errorf("server: shutdown: %w", shutdownErr)
	}
	return closeErr
}

func (s *Server) close(ctx context.Context) error {
	var closeErr error
	s.closeOnce.Do(func() {
		if s.engine != nil {
			if err := s.engine.Shutdown(ctx); err != nil {
				closeErr = fmt.Errorf("server: engine shutdown: %w", err)
				s.log.Warn("engine shutdown failed", "error", err)
			}
		}
		s.closeTelegram()
		if s.statFlusher != nil {
			s.statFlusher.Close(ctx)
		}
		if s.store != nil {
			s.store.Close()
		}
	})
	return closeErr
}

// maintenanceLoop reclaims abandoned callback rows and bounds in-memory task
// trackers so long-running processes do not accumulate terminal state forever.
func (s *Server) maintenanceLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runMaintenance(ctx)
		}
	}
}

func (s *Server) runMaintenance(ctx context.Context) {
	if s.store != nil {
		if purged, err := s.store.PurgeTelegramCallbacks(ctx, 15*time.Minute); err != nil {
			s.log.Warn("telegram callback purge failed", "error", err)
		} else if purged > 0 {
			s.log.Info("telegram callbacks purged", "count", purged)
		}
	}
	if s.engine != nil {
		ttl := s.cfg.TaskTTL
		if ttl <= 0 {
			ttl = 30 * time.Minute
		}
		maxTasks := s.cfg.MaxTrackedTasks
		if maxTasks <= 0 {
			maxTasks = 1024
		}
		expired := s.engine.Tracker().EvictExpired(ttl)
		overflow := s.engine.Tracker().EvictOverflow(maxTasks)
		if expired > 0 || overflow > 0 {
			s.log.Info("download tracker reclaimed", "expired", expired, "overflow", overflow)
		}
		// Coordinated artifact cleanup: every task TTL tick also sweeps the
		// artifact root for stale completed files, but only files older than
		// the engine's CompletedFileTTL. Cleanup is lease-aware so a served
		// file is preserved until the next tick.
		cfg := s.engine.Config()
		completedTTL := cfg.CompletedFileTTL
		if completedTTL <= 0 {
			completedTTL = 35 * time.Minute
		}
		if removed, err := s.engine.CleanupOlderThan(".", completedTTL); err != nil {
			s.log.Warn("partial artifact cleanup failed", "error", err)
		} else if removed > 0 {
			s.log.Info("partial artifacts reclaimed", "count", removed)
		}
			if removed, err := s.engine.CleanupBatch(128); err != nil {
				s.log.Warn("orphan artifact cleanup failed", "error", err)
		} else if removed > 0 {
				s.log.Info("orphan artifacts reclaimed", "count", removed)
	}
		}
}
