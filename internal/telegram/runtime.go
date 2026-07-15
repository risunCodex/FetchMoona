package telegram

import (
	"context"
	"fmt"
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

// Runtime owns the Telegram trust boundary. It can run its own HTTP server
// or expose a handler for mounting on an external server.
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

// Handler exposes only the (in production) guarded webhook endpoint for
// mounting on an external server. Liveness/readiness are provided by the
// hosting server.
func (r *Runtime) Handler() (http.Handler, error) {
	if r.config.IsDevelopment() {
		// Development mode uses polling; no webhook handler needed.
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "Telegram webhook not available in development mode", http.StatusServiceUnavailable)
		}), nil
	}
	webhook, err := NewWebhookHandler(r.config.WebhookSecret, r.config.MaxBodyBytes, r.dispatcher)
	if err != nil {
		return nil, err
	}
	return webhook, nil
}

// Run starts the Telegram runtime: registers the production webhook or
// removes it for development polling, and starts the poller in development.
// When mounted on an external server, the caller is responsible for
// graceful shutdown and context cancellation.
func (r *Runtime) Run(ctx context.Context) error {
	if r.config.IsDevelopment() {
		if err := r.api.DeleteWebhook(ctx); err != nil {
			return fmt.Errorf("telegram: delete development webhook: %w", err)
		}
		poller, err := NewPoller(r.api, r.dispatcher)
		if err != nil {
			return err
		}
		r.ready.Store(true)
		defer r.ready.Store(false)
		return poller.Run(ctx)
	}

	// Production: register webhook
	if err := r.api.SetWebhook(ctx, r.config.WebhookURL, r.config.WebhookSecret); err != nil {
		return fmt.Errorf("telegram: register webhook: %w", err)
	}
	r.ready.Store(true)
	defer r.ready.Store(false)

	<-ctx.Done()
	return nil
}
