package botapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	botconfig "fetchmoona/internal/bot/config"
	"fetchmoona/internal/bot/handlers"
	"fetchmoona/internal/bot/middleware"
	"fetchmoona/internal/bot/services"
	"fetchmoona/internal/availability"
	"fetchmoona/internal/usage"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	tele "gopkg.in/telebot.v4"
)

var ErrPermanentStartFailure = errors.New("permanent bot startup failure")

type Runtime struct {
	cfg      *botconfig.Config
	pool     *pgxpool.Pool
	bot      *tele.Bot
	userSvc  *services.UserService
	session  services.BotSessionStore
	dlSvc    *services.DownloadService
	rateSvc  *services.RateLimitService
	usageSvc usage.UsageService
	statsSvc *services.StatsService
	availSvc *availability.DBService
	stopOnce sync.Once
}

func Run(ctx context.Context, cfg *botconfig.Config) error {
	rt, err := NewRuntime(ctx, cfg)
	if err != nil {
		return err
	}
	defer rt.Close()

	return rt.StartPolling(ctx)
}

func NewRuntime(ctx context.Context, cfg *botconfig.Config) (*Runtime, error) {
	if err := cfg.ValidateBotRuntime(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPermanentStartFailure, err)
	}

	dbConfig, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse bot dsn: %w", err)
	}

	// Disable prepared statement caching for compatibility with transaction-mode poolers.
	dbConfig.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol

	pool, err := pgxpool.NewWithConfig(ctx, dbConfig)
	if err != nil {
		return nil, err
	}

	sessionStore, err := services.NewRedisBotSessionStore(cfg)
	if err != nil {
		pool.Close()
		return nil, err
	}

	rt := &Runtime{
		cfg:      cfg,
		pool:     pool,
		session:  sessionStore,
		userSvc:  services.NewUserService(pool, sessionStore),
		dlSvc:    services.NewDownloadService(cfg),
		statsSvc: services.NewStatsService(pool),
	}
	usageSvc, usageErr := usage.NewService(ctx, cfg.DatabaseURL)
	if usageErr != nil {
		pool.Close()
		_ = sessionStore.Close()
		return nil, usageErr
	}
	rt.usageSvc = usageSvc
	rt.rateSvc = services.NewRateLimitService(cfg, usageSvc)
	if usageSvc.Enabled() {
		rt.availSvc = availability.NewDBService(usageSvc.Pool(), 15*time.Second)
	}

	b, err := tele.NewBot(tele.Settings{
		Token:   cfg.TelegramToken,
		Poller:  &tele.LongPoller{Timeout: 10 * time.Second},
		Client:  services.NewHTTPClient(cfg.BotUserAgent, 30*time.Second),
		Offline: cfg.DeliveryMode() == botconfig.DeliveryModeWebhook,
		OnError: func(err error, c tele.Context) {
			if c != nil {
				slog.Error("bot_runtime_error", "error", err, "chat_id", c.Chat().ID, "sender_id", c.Sender().ID)
				return
			}
			slog.Error("bot_runtime_error", "error", err)
		},
	})
	if err != nil {
		usageSvc.Close()
		pool.Close()
		if isPermanentTelegramStartupError(err) {
			return nil, fmt.Errorf("%w: %v", ErrPermanentStartFailure, err)
		}
		return nil, err
	}
	rt.bot = b
	rt.registerHandlers()

	return rt, nil
}

func (r *Runtime) registerHandlers() {
	authMw := middleware.NewAuth(r.cfg, r.userSvc)
	if r.availSvc != nil {
		authMw = authMw.WithAvailability(r.availSvc)
	}
	loggerMw := middleware.Logging

	r.bot.Handle("/start", loggerMw(authMw.Wrap(handlers.StartHandler(r.userSvc))))
	r.bot.Handle("/help", loggerMw(authMw.Wrap(handlers.HelpHandler)))
	r.bot.Handle("/status", loggerMw(authMw.Wrap(handlers.StatusHandler(r.userSvc))))
	r.bot.Handle("/link", loggerMw(authMw.Wrap(handlers.LinkHandler(r.userSvc))))

	r.bot.Handle("/stats", loggerMw(authMw.Wrap(handlers.StatsHandler(r.cfg, r.statsSvc))))
	r.bot.Handle("/plan", loggerMw(authMw.Wrap(handlers.PlanHandler(r.cfg, r.userSvc))))
	r.bot.Handle("/ban", loggerMw(authMw.Wrap(handlers.BanHandler(r.cfg, r.userSvc))))
	r.bot.Handle("/unban", loggerMw(authMw.Wrap(handlers.UnbanHandler(r.cfg, r.userSvc))))
	r.bot.Handle("/broadcast", loggerMw(authMw.Wrap(handlers.BroadcastHandler(r.cfg, r.userSvc))))

	r.bot.Handle(tele.OnCallback, loggerMw(authMw.Wrap(handlers.CallbackHandler(r.userSvc, r.dlSvc, r.rateSvc))))
	r.bot.Handle(tele.OnQuery, loggerMw(handlers.InlineHandler(r.dlSvc)))
	r.bot.Handle(tele.OnText, loggerMw(authMw.Wrap(handlers.DownloadHandler(r.userSvc, r.dlSvc, r.rateSvc))))
}

func (r *Runtime) StartPolling(ctx context.Context) error {
	if err := r.bot.RemoveWebhook(true); err != nil && !isIgnorableDeleteWebhookError(err) {
		if isPermanentTelegramStartupError(err) {
			return fmt.Errorf("%w: %v", ErrPermanentStartFailure, err)
		}
		slog.Warn("bot_delete_webhook_failed_continuing", "error", err)
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(2 * time.Second):
	}

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			r.Stop()
		case <-done:
		}
	}()

	slog.Info("bot_starting", "mode", "long_polling")
	r.bot.Start()
	close(done)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

func (r *Runtime) ConfigureWebhook() error {
	if r.cfg.DeliveryMode() != botconfig.DeliveryModeWebhook {
		return nil
	}
	wh := &tele.Webhook{
		Endpoint:    &tele.WebhookEndpoint{PublicURL: r.cfg.WebhookURL},
		SecretToken: r.cfg.WebhookSecret,
	}
	if err := r.bot.SetWebhook(wh); err != nil {
		if isPermanentTelegramStartupError(err) {
			return fmt.Errorf("%w: %v", ErrPermanentStartFailure, err)
		}
		return err
	}
	slog.Info("bot_webhook_configured", "url", r.cfg.WebhookURL, "path", r.cfg.WebhookPath())
	return nil
}

func (r *Runtime) HandleWebhook(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.cfg.WebhookSecret != "" {
		if req.Header.Get("X-Telegram-Bot-Api-Secret-Token") != r.cfg.WebhookSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
	}
	defer req.Body.Close()
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, r.cfg.WebhookMaxBytes))
	if err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}

	var update tele.Update
	if err := json.Unmarshal(body, &update); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	r.bot.ProcessUpdate(update)
	w.WriteHeader(http.StatusOK)
}

func (r *Runtime) Stop() {
	r.stopOnce.Do(func() {
		if r.bot != nil {
			r.bot.Stop()
		}
	})
}

func (r *Runtime) Close() {
	r.Stop()
	if r.usageSvc != nil {
		r.usageSvc.Close()
	}
	if r.pool != nil {
		r.pool.Close()
	}
	if r.session != nil {
		_ = r.session.Close()
	}
}

func (r *Runtime) DeliveryMode() botconfig.DeliveryMode {
	return r.cfg.DeliveryMode()
}

func (r *Runtime) WebhookPath() string {
	return r.cfg.WebhookPath()
}

func IsPermanentStartError(err error) bool {
	return errors.Is(err, ErrPermanentStartFailure)
}

func isPermanentTelegramStartupError(err error) bool {
	message := strings.ToLower(strings.TrimSpace(err.Error()))
	if message == "" {
		return false
	}
	return strings.Contains(message, "not found") || strings.Contains(message, "unauthorized") || strings.Contains(message, "forbidden")
}

func isIgnorableDeleteWebhookError(err error) bool {
	message := strings.ToLower(strings.TrimSpace(err.Error()))
	if message == "" {
		return false
	}
	return strings.Contains(message, "unexpected end of json input") || strings.Contains(message, "decode response body")
}
