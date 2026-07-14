package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"fetchmoona/internal/accounts"
	"fetchmoona/internal/api"
	"fetchmoona/internal/cache"
	"fetchmoona/internal/config"
	"fetchmoona/internal/download"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/ffmpeg"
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
	"fetchmoona/internal/workspace"

	"github.com/lmittmann/tint"
)

const version = "3.1.0"

func main() {
	printBanner()

	cfg := config.Load()
	logger := newLogger(cfg)
	slog.SetDefault(logger)
	if err := cfg.ValidateStartupSecurity(); err != nil {
		logger.Error("unsafe production configuration", "error", err)
		os.Exit(1)
	}
	if err := cfg.ValidateProduction(); err != nil {
		logger.Error("invalid production configuration", "error", err)
		os.Exit(1)
	}

	var accountStore *accounts.Store
	if cfg.AccountsEnabled {
		if err := cfg.ValidateAccounts(); err != nil {
			logger.Error("invalid account platform configuration", "error", err)
			os.Exit(1)
		}
		startupCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		store, err := openAccountStore(startupCtx, cfg)
		cancel()
		if err != nil {
			logger.Error("canonical account platform unavailable", "error", err)
			os.Exit(1)
		}
		accountStore = store
		defer accountStore.Close()
		step("Accounts", "PostgreSQL migrations applied")
	}

	// Shared HTTP client (uTLS browser emulation) and cookie pool.
	step("TLS Client", "Chrome_146 + Firefox_147 h2 fingerprint")
	client := httpx.NewClient(httpx.WithLogger(logger))
	if client == nil {
		logger.Error("TLS client init failed")
		os.Exit(1)
	}
	pool := cookie.NewPool()

	// Extractor registry with all platforms.
	nativeCount := 7
	step("Extractors", fmt.Sprintf("%d native platforms registered", nativeCount))
	registry := extract.NewRegistry(cfg.ExtractTimeout,
		twitter.NewExtractor(client, pool),
		facebook.NewExtractor(client, pool),
		instagram.NewExtractor(client, pool),
		tiktok.NewExtractor(client, pool),
		threads.NewExtractor(client, pool),
		pixiv.NewExtractor(client, pool),
		pinterest.NewExtractor(client, pool),
		ytdlp.NewExtractor(pool), // catch-all — must be last
	)

	// yt-dlp availability.
	if ytdlp.Available() {
		step("yt-dlp", fmt.Sprintf("available (%s), universal fallback enabled", ytdlp.BinaryPath()))
	} else {
		step("yt-dlp", "not found — only native platforms supported")
	}

	// Workspace initialization (temp dir lifecycle).
	step("Workspace", cfg.DownloadDir)
	workspace.SetRoot(cfg.DownloadDir)
	if err := workspace.EnsureRoot(); err != nil {
		logger.Error("workspace init failed", "error", err)
		os.Exit(1)
	}

	// Download engine.
	step("Downloader", fmt.Sprintf("chunks 2MB, workers 4->12, stale %s", cfg.DownloadStaleTimeout))
	dlCfg := download.DefaultConfig()
	dlCfg.Concurrency = cfg.DownloadConcurrency
	dlCfg.StaleTimeout = cfg.DownloadStaleTimeout
	dlCfg.OutputDir = workspace.Dir("downloads")
	if cfg.MaxFileSizeMB == 0 {
		dlCfg.MaxFileSize = 1<<62 - 1 // effectively unlimited
	} else {
		dlCfg.MaxFileSize = int64(cfg.MaxFileSizeMB) * 1024 * 1024
	}
	engine := download.NewEngine(client, dlCfg)

	// Startup cleanup of orphaned temp files.
	if n, err := workspace.Cleanup(); err != nil {
		logger.Warn("startup cleanup failed", "error", err)
	} else if n > 0 {
		step("Cleanup", fmt.Sprintf("%d orphaned artifacts removed", n))
	}

	// Background task eviction.
	step("Eviction", fmt.Sprintf("TTL %s, max %d tasks", cfg.TaskTTL, cfg.MaxTrackedTasks))
	stopEvict := startEviction(engine, cfg, logger)
	defer close(stopEvict)

	// Extract result cache.
	step("Cache", "in-memory LRU, TTL 10m, max 256 entries")
	extractCache, err := cache.New(workspace.Dir("cache"), 10*time.Minute, 256)
	if err != nil {
		logger.Warn("cache init failed, running without cache", "error", err)
	}

	// FFmpeg availability.
	if ffmpeg.Available() {
		step("FFmpeg", "available (merge/convert enabled)")
	} else {
		step("FFmpeg", "not found (merge/convert disabled)")
	}

	// Rate limiting.
	if cfg.RateLimitRPM > 0 {
		step("Rate Limit", fmt.Sprintf("%d req/min per IP", cfg.RateLimitRPM))
	} else {
		step("Rate Limit", "disabled")
	}

	fmt.Println()

	// HTTP server.
	var server *api.Server
	if accountStore == nil {
		server = api.NewServer(cfg, logger, registry, engine, pool, extractCache, client, version)
	} else {
		server = api.NewServer(cfg, logger, registry, engine, pool, extractCache, client, version, accountStore)
	}
	serverCtx, serverCancel := context.WithCancel(context.Background())
	defer serverCancel()
	srv := &http.Server{
		Addr:              cfg.Addr(),
		Handler:           server.Handler(serverCtx),
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		MaxHeaderBytes:    1 << 20,
	}

	runServer(srv, cfg, logger)
}

func openAccountStore(ctx context.Context, cfg config.Config) (*accounts.Store, error) {
	pool, err := accounts.NewPoolWithConfig(ctx, cfg.DatabaseURL, int32(cfg.DatabaseMaxConns), int32(cfg.DatabaseMinConns))
	if err != nil {
		return nil, err
	}
	store, err := accounts.NewStore(pool, accounts.Options{
		LinkCodeTTL:     cfg.AccountLinkCodeTTL,
		TelemetryPepper: cfg.AccountTelemetryPepper,
	})
	if err != nil {
		pool.Close()
		return nil, err
	}
	if err := store.Migrate(ctx); err != nil {
		store.Close()
		return nil, err
	}
	return store, nil
}

// newLogger builds a slog logger based on config (pretty via tint, or JSON).
func newLogger(cfg config.Config) *slog.Logger {
	level := parseLevel(cfg.LogLevel)
	var handler slog.Handler
	if cfg.LogFormat == "json" {
		handler = slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})
	} else {
		handler = tint.NewHandler(os.Stdout, &tint.Options{Level: level, TimeFormat: time.Kitchen})
	}
	return slog.New(handler)
}

// startEviction runs a ticker that evicts expired and overflow tasks.
func startEviction(engine *download.Engine, cfg config.Config, logger *slog.Logger) chan struct{} {
	stop := make(chan struct{})
	tracker := engine.Tracker()
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				expired := tracker.EvictExpired(cfg.TaskTTL)
				overflow := tracker.EvictOverflow(cfg.MaxTrackedTasks)
				if expired+overflow > 0 {
					logger.Debug("evicted tasks", "expired", expired, "overflow", overflow)
				}
			}
		}
	}()
	return stop
}

// runServer starts the HTTP server and handles graceful shutdown.
func runServer(srv *http.Server, cfg config.Config, logger *slog.Logger) {
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	step("Server", fmt.Sprintf("listening on %s", cfg.Addr()))
	fmt.Println()

	select {
	case err := <-errCh:
		logger.Error("server failed", "error", err)
		return
	case <-quit:
		logger.Info("shutting down")
		ctx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			logger.Error("shutdown error", "error", err)
		}
		logger.Info("server stopped")
	}
}

// parseLevel maps a string to an slog.Level.
func parseLevel(s string) slog.Level {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// printBanner prints the ASCII art startup banner.
func printBanner() {
	banner := `
    ___     _       _     __  __
   / __\___| |_ ___| |__ |  \/  | ___   ___  _ __   __ _
  / _\/ _ \ __/ __| '_ \| |\/| |/ _ \ / _ \| '_ \ / _' |
 / / |  __/ || (__| | | | |  | | (_) | (_) | | | | (_| |
 \/   \___|\__\___|_| |_|_|  |_|\___/ \___/|_| |_|\__,_|
                                              go v` + version + `
`
	fmt.Print(banner)
	fmt.Println("  Initializing...")
	fmt.Println()
}

// step prints a formatted initialization step.
func step(name, detail string) {
	fmt.Printf("  \033[32m+\033[0m %-14s %s\n", name, detail)
}
