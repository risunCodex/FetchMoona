package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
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
