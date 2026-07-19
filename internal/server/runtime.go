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
	listener, err := net.Listen("tcp", s.cfg.Addr())
	if err != nil {
		s.close()
		return fmt.Errorf("server: listen on %s: %w", s.cfg.Addr(), err)
	}

	errCh := make(chan error, 2)
	go func() {
		if serveErr := s.http.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- fmt.Errorf("server: serve: %w", serveErr)
		}
	}()
	go s.maintenanceLoop(ctx)
	if s.telegram != nil {
		go func() {
			if telegramErr := s.telegram.Run(ctx); telegramErr != nil && ctx.Err() == nil {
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
		s.close()
		return runErr
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
	defer cancel()
	shutdownErr := s.http.Shutdown(shutdownCtx)
	s.close()
	if shutdownErr != nil {
		return fmt.Errorf("server: shutdown: %w", shutdownErr)
	}
	return nil
}

func (s *Server) close() {
	s.closeOnce.Do(func() {
		if s.engine != nil {
			s.engine.CancelAll()
			if _, err := s.engine.Cleanup(); err != nil {
				s.log.Warn("artifact cleanup failed", "error", err)
			}
		}
		s.closeTelegram()
		if s.store != nil {
			s.store.Close()
		}
	})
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
	}
}
