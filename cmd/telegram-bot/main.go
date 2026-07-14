// telegram-bot is a dedicated Telegram runtime. Its composition root connects
// account/quota and shared-media adapters directly through internal/telegram.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"fetchmoona/internal/accounts"
	"fetchmoona/internal/config"
	"fetchmoona/internal/download"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/httpx"
	"fetchmoona/internal/httpx/cookie"
	"fetchmoona/internal/platform/facebook"
	"fetchmoona/internal/platform/instagram"
	"fetchmoona/internal/platform/pinterest"
	"fetchmoona/internal/platform/pixiv"
	"fetchmoona/internal/platform/threads"
	"fetchmoona/internal/platform/tiktok"
	"fetchmoona/internal/platform/twitter"
	"fetchmoona/internal/platform/ytdlp"
	"fetchmoona/internal/telegram"
	"fetchmoona/internal/workspace"
)

func main() {
	cfg := config.Load()

	// Production startup fails closed when shared dependencies are missing.
	if err := cfg.ValidateProduction(); err != nil {
		slog.Error("production configuration validation failed", "error", err)
		os.Exit(1)
	}

	runtimeConfig := telegram.Config{
		Environment:     cfg.Environment,
		BotToken:        cfg.TelegramBotToken,
		WebhookURL:      cfg.TelegramWebhookURL,
		WebhookSecret:   cfg.TelegramWebhookSecret,
		ListenAddr:      cfg.TelegramListenAddr,
		RedisURL:        cfg.TelegramRedisURL,
		MaxBodyBytes:    cfg.TelegramMaxBodyBytes,
		ShutdownTimeout: cfg.ShutdownTimeout,
	}
	if err := runtimeConfig.Validate(); err != nil {
		slog.Error("invalid Telegram configuration", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	deps, closeDependencies, err := dependencies(ctx, cfg)
	if err != nil {
		slog.Error("Telegram runtime dependencies unavailable", "error", err)
		os.Exit(1)
	}
	defer closeDependencies()
	runtime, err := telegram.NewRuntime(runtimeConfig, deps)
	if err != nil {
		slog.Error("Telegram runtime initialization failed", "error", err)
		os.Exit(1)
	}

	if err := runtime.Run(ctx); err != nil {
		slog.Error("Telegram runtime stopped", "error", err)
		os.Exit(1)
	}
}

// dependencies composes only trusted in-process FetchMoona components. It
// deliberately never calls the public HTTP API: Telegram uses the existing
// extractor Registry and download Engine directly. Production Redis is shared
// by callback and guest-quota stores before the runtime declares readiness.
func dependencies(ctx context.Context, cfg config.Config) (telegram.Dependencies, func(), error) {
	if err := cfg.ValidateAccounts(); err != nil {
		return telegram.Dependencies{}, func() {}, err
	}

	client := httpx.NewClient()
	if client == nil {
		return telegram.Dependencies{}, func() {}, fmt.Errorf("telegram: initialize shared HTTP client")
	}
	pool := cookie.NewPool()
	registry := extract.NewRegistry(cfg.ExtractTimeout,
		twitter.NewExtractor(client, pool),
		facebook.NewExtractor(client, pool),
		instagram.NewExtractor(client, pool),
		tiktok.NewExtractor(client, pool),
		threads.NewExtractor(client, pool),
		pixiv.NewExtractor(client, pool),
		pinterest.NewExtractor(client, pool),
		ytdlp.NewExtractor(pool),
	)

	workspace.SetRoot(cfg.DownloadDir)
	if err := workspace.EnsureRoot(); err != nil {
		return telegram.Dependencies{}, func() {}, fmt.Errorf("telegram: initialize download workspace: %w", err)
	}
	downloadConfig := download.DefaultConfig()
	downloadConfig.Concurrency = cfg.DownloadConcurrency
	downloadConfig.StaleTimeout = cfg.DownloadStaleTimeout
	downloadConfig.OutputDir = workspace.Dir("downloads")
	downloadConfig.MaxConcurrentDownloads = cfg.MaxConcurrentDownloads
	downloadConfig.MaxConcurrentPerIP = cfg.MaxConcurrentPerIP
	downloadConfig.QueueTimeout = cfg.DownloadQueueTimeout
	downloadConfig.MinDiskSpaceGB = cfg.MinDiskSpaceGB
	if cfg.MaxFileSizeMB == 0 {
		downloadConfig.MaxFileSize = 1<<62 - 1
	} else {
		downloadConfig.MaxFileSize = int64(cfg.MaxFileSizeMB) * 1024 * 1024
	}
	engine := download.NewEngine(client, downloadConfig)

	var store *accounts.Store
	closeStore := func() {}
	if cfg.AccountsEnabled {
		var err error
		store, err = accounts.Open(ctx, cfg.DatabaseURL, accounts.Options{
			LinkCodeTTL:     cfg.AccountLinkCodeTTL,
			TelemetryPepper: cfg.AccountTelemetryPepper,
		})
		if err != nil {
			return telegram.Dependencies{}, func() {}, fmt.Errorf("telegram: open account Store: %w", err)
		}
		closeStore = store.Close
	}

	guestQuota, closeGuestQuota, err := guestQuotaStore(ctx, cfg)
	if err != nil {
		closeStore()
		return telegram.Dependencies{}, func() {}, err
	}
	accountQuota, err := telegram.NewAccountQuotaAdapter(store, guestQuota)
	if err != nil {
		closeGuestQuota()
		closeStore()
		return telegram.Dependencies{}, func() {}, err
	}
	mediaCore, err := telegram.NewMediaCoreAdapter(registry, engine)
	if err != nil {
		closeGuestQuota()
		closeStore()
		return telegram.Dependencies{}, func() {}, err
	}

	var callbacks telegram.CallbackStore
	closeCallbacks := func() {}
	if cfg.Environment == telegram.EnvironmentProduction {
		redisCallbacks, err := telegram.NewRedisCallbackStore(ctx, cfg.TelegramRedisURL, 10*time.Minute)
		if err != nil {
			closeGuestQuota()
			closeStore()
			return telegram.Dependencies{}, func() {}, err
		}
		callbacks = redisCallbacks
		closeCallbacks = func() { _ = redisCallbacks.Close() }
	}
	return telegram.Dependencies{
			Accounts:  accountQuota,
			Media:     mediaCore,
			Callbacks: callbacks,
		}, func() {
			closeCallbacks()
			closeGuestQuota()
			closeStore()
		}, nil
}

// guestQuotaStore permits a process-local quota only in explicit development.
// Production unlinked users consume a shared Redis-backed daily quota across
// every bot replica and startup fails when that dependency is unavailable.
func guestQuotaStore(ctx context.Context, cfg config.Config) (telegram.GuestQuotaStore, func(), error) {
	if cfg.Environment == telegram.EnvironmentDevelopment {
		store, err := telegram.NewDevelopmentGuestQuotaStore(cfg.Environment)
		return store, func() {}, err
	}
	store, err := telegram.NewRedisGuestQuotaStore(ctx, cfg.TelegramRedisURL, 3)
	if err != nil {
		return nil, func() {}, err
	}
	return store, func() { _ = store.Close() }, nil
}
