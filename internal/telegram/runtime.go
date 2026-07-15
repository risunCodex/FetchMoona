package telegram

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

// Dependencies are injected by the application composition root. The Telegram
// runtime cannot operate without account/quota and shared media adapters.
type Dependencies struct {
	Accounts  AccountQuota
	Media     MediaCore
	Callbacks CallbackStore
	API       TelegramAPI
}

// Runtime owns the Telegram trust boundary and its dedicated HTTP server.
type Runtime struct {
	config     Config
	api        TelegramAPI
	dispatcher *CommandDispatcher
	ready      atomic.Bool
}

func NewRuntime(config Config, deps Dependencies) (*Runtime, error) {
	config = config.WithDefaults()
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if deps.Accounts == nil || deps.Media == nil {
		return nil, fmt.Errorf("telegram: account/quota and media core adapters are required")
	}
	api := deps.API
	if api == nil {
		client, err := NewClient(config.BotToken, nil)
		if err != nil {
			return nil, err
		}
		api = client
	}
	callbacks := deps.Callbacks
	if config.IsDevelopment() && callbacks == nil {
		var err error
		callbacks, err = NewDevelopmentCallbackStore(config.Environment, 10*time.Minute)
		if err != nil {
			return nil, err
		}
	}
	if callbacks == nil {
		return nil, fmt.Errorf("telegram: production requires an injected shared callback store")
	}
	dispatcher, err := NewCommandDispatcher(deps.Accounts, deps.Media, api, callbacks)
	if err != nil {
		return nil, err
	}
	return &Runtime{config: config, api: api, dispatcher: dispatcher}, nil
}

// Handler exposes only liveness, readiness, and (in production) a guarded
// webhook endpoint. http.Server.Shutdown drains in-flight webhook handlers.
func (r *Runtime) Handler() (http.Handler, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !r.ready.Load() {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	if !r.config.IsDevelopment() {
		webhook, err := NewWebhookHandler(r.config.WebhookSecret, r.config.MaxBodyBytes, r.dispatcher)
		if err != nil {
			return nil, err
		}
		mux.Handle("POST /webhook/telegram", webhook)
	}
	return mux, nil
}

// Run registers the production webhook or removes it for explicit development
// polling, serves health endpoints, and drains HTTP handlers on cancellation.
func (r *Runtime) Run(ctx context.Context) error {
	handler, err := r.Handler()
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", r.config.ListenAddr)
	if err != nil {
		return fmt.Errorf("telegram: listen on %s: %w", r.config.ListenAddr, err)
	}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	if r.config.IsDevelopment() {
		if err := r.api.DeleteWebhook(ctx); err != nil {
			_ = srv.Close()
			return fmt.Errorf("telegram: delete development webhook: %w", err)
		}
	} else if err := r.api.SetWebhook(ctx, r.config.WebhookURL, r.config.WebhookSecret); err != nil {
		_ = srv.Close()
		return fmt.Errorf("telegram: register webhook: %w", err)
	}
	r.ready.Store(true)
	if r.config.IsDevelopment() {
		poller, err := NewPoller(r.api, r.dispatcher)
		if err != nil {
			_ = srv.Close()
			return err
		}
		go func() {
			if err := poller.Run(ctx); err != nil {
				errCh <- err
			}
		}()
	}
	defer r.ready.Store(false)

	select {
	case err := <-errCh:
		return fmt.Errorf("telegram: runtime server: %w", err)
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), r.config.ShutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("telegram: drain HTTP handlers: %w", err)
		}
		return nil
	}
}
