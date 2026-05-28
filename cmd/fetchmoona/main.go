package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	botconfig "fetchmoona/internal/bot/config"
	"fetchmoona/internal/botapp"
	"github.com/joho/godotenv"

	api "fetchmoona/internal/api"
	apimiddleware "fetchmoona/internal/api/middleware"
	config "fetchmoona/internal/config"
	"fetchmoona/internal/database"
	extract "fetchmoona/internal/extract"
	logging "fetchmoona/internal/logging"
	"fetchmoona/internal/media"
	"fetchmoona/internal/outbound"
	"fetchmoona/internal/platform"
	facebookplatform "fetchmoona/internal/platform/facebook"
	instagramplatform "fetchmoona/internal/platform/instagram"
	pixivplatform "fetchmoona/internal/platform/pixiv"
	threadsplatform "fetchmoona/internal/platform/threads"
	tiktokplatform "fetchmoona/internal/platform/tiktok"
	twitterplatform "fetchmoona/internal/platform/twitter"
	"fetchmoona/internal/platform/ytdlp"
	runtime "fetchmoona/internal/runtime"
	"fetchmoona/internal/storage"
	"fetchmoona/internal/usage"
	"github.com/jackc/pgx/v5/pgxpool"
)

const Version = "2.3.0"

type app struct {
	server        *http.Server
	jobManager    *storage.JobManager
	cache         *extract.FileCache
	merger        *media.Merger
	artifactStore *storage.ArtifactStore
	usageSvc      usage.UsageService
	hybridStats   *api.HybridStatsStore
	dbPool        *pgxpool.Pool
	botRuntime    *botapp.Runtime
	mediaLimiter  *apimiddleware.RateLimiter
	jobLimiter    *apimiddleware.RateLimiter
}

func (a *app) Shutdown(ctx context.Context) error {
	var errs []error

	if a.botRuntime != nil {
		slog.Info("shutdown_phase", "phase", "bot")
		a.botRuntime.Close()
	}

	slog.Info("shutdown_phase", "phase", "http_server")
	if err := a.server.Shutdown(ctx); err != nil {
		errs = append(errs, fmt.Errorf("server shutdown: %w", err))
	}

	slog.Info("shutdown_phase", "phase", "job_manager")
	if a.jobManager != nil {
		if err := a.jobManager.Shutdown(ctx); err != nil {
			slog.Warn("job_manager_shutdown_drain_timeout", "error", err)
		}
		if err := a.jobManager.Close(); err != nil {
			errs = append(errs, fmt.Errorf("job manager close: %w", err))
		}
	}

	slog.Info("shutdown_phase", "phase", "caches_and_workers")
	if a.cache != nil {
		a.cache.Close()
	}
	if a.merger != nil {
		a.merger.Stop()
	}
	if a.artifactStore != nil {
		a.artifactStore.Close()
	}
	if a.usageSvc != nil {
		a.usageSvc.Close()
	}
	if a.hybridStats != nil {
		a.hybridStats.Close()
	}
	if a.mediaLimiter != nil {
		a.mediaLimiter.Stop()
	}
	if a.jobLimiter != nil {
		a.jobLimiter.Stop()
	}

	slog.Info("shutdown_phase", "phase", "database")
	if a.dbPool != nil {
		a.dbPool.Close()
	}

	if len(errs) > 0 {
		return fmt.Errorf("shutdown errors: %v", errs)
	}
	return nil
}

// deps holds all initialized services wired together.
type deps struct {
	logger          *slog.Logger
	extractSvc      api.ExtractService
	downloader      api.DownloadService
	merger          api.MergeService
	mergerConcrete  *media.Merger // Concrete type for cleanup
	converter       api.ConvertService
	jobManager      *storage.JobManager
	artifactStore   *storage.ArtifactStore
	guard           *outbound.Guard
	httpClient      *outbound.Client
	cache           *extract.FileCache
	depStatus       map[string]string
	usageSvc        usage.UsageService
	hybridStats     *api.HybridStatsStore
	dbPool          *pgxpool.Pool
	availabilitySvc *usage.AvailService
}

func buildDependencies(cfg config.Config) (*deps, error) {
	logger, err := logging.NewLogger(logging.Config{Level: cfg.Logging.Level, Format: cfg.Logging.Format})
	if err != nil {
		return nil, err
	}

	guard, err := outbound.NewGuard(nil, outbound.Options{
		BlockedCIDRs: cfg.Outbound.BlockedCIDRs,
	})
	if err != nil {
		return nil, err
	}

	httpClient := outbound.NewHTTPClient(guard, outbound.HTTPClientOptions{
		Timeout:               cfg.Extraction.Timeout,
		MaxIdleConns:          cfg.Outbound.MaxIdleConns,
		MaxIdleConnsPerHost:   cfg.Outbound.MaxIdleConnsPerHost,
		MaxConnsPerHost:       cfg.Outbound.MaxConnsPerHost,
		IdleConnTimeout:       cfg.Outbound.IdleConnTimeout,
		ResponseHeaderTimeout: cfg.Outbound.ResponseHeaderTimeout,
	})

	cache, err := extract.NewFileCache(cfg.Cache.Dir, cfg.Cache.TTL)
	if err != nil {
		return nil, err
	}

	artifactStore, err := storage.NewArtifactStore(cfg.Artifacts.Dir, cfg.Artifacts.TTL, cfg.Artifacts.MaxBytes)
	if err != nil {
		return nil, err
	}

	jobManager, err := storage.NewJobManager(cfg.Jobs.Dir, artifactStore, cfg.Jobs.Timeout, 0)
	if err != nil {
		return nil, err
	}

	var dbPool *pgxpool.Pool
	dsn := strings.TrimSpace(cfg.Usage.PostgresDSN)
	if dsn != "" {
		pool, poolErr := database.NewPool(context.Background(), dsn, database.PoolConfig{})
		if poolErr != nil {
			logger.Warn("database_pool_disabled", "reason", poolErr)
		} else {
			dbPool = pool
		}
	}

	usageSvc, err := usage.NewService(context.Background(), dbPool)
	if err != nil {
		return nil, err
	}

	var hybridStats *api.HybridStatsStore
	if dbPool != nil && !strings.EqualFold(strings.TrimSpace(os.Getenv("ENABLE_DB_STATS")), "false") {
		hybridStats = api.NewHybridStatsStore(dbPool, logger)
	}

	var availabilitySvc *usage.AvailService
	if usageSvc != nil && usageSvc.Enabled() {
		availabilitySvc = usage.NewAvailService(usageSvc.Pool(), 15*time.Second)
	}

	// Platform extractors
	breakerRegistry := platform.NewBreakerRegistry(5, 30*time.Second)
	twitterClient := twitterplatform.NewClient(httpClient, "")
	registry := extract.NewRegistry(
		extract.Entry{Platform: "twitter", Extractor: platform.NewGuardedExtractor(twitterplatform.NewExtractor(twitterClient), breakerRegistry, "twitter")},
		extract.Entry{Platform: "tiktok", Extractor: platform.NewGuardedExtractor(tiktokplatform.NewExtractor(nil), breakerRegistry, "tiktok")},
		extract.Entry{Platform: "instagram", Extractor: platform.NewGuardedExtractor(instagramplatform.NewExtractor(httpClient), breakerRegistry, "instagram")},
		extract.Entry{Platform: "threads", Extractor: platform.NewGuardedExtractor(threadsplatform.NewExtractor(httpClient), breakerRegistry, "threads")},
		extract.Entry{Platform: "facebook", Extractor: platform.NewGuardedExtractor(facebookplatform.NewExtractor(httpClient.HTTPClient()), breakerRegistry, "facebook")},
		extract.Entry{Platform: "pixiv", Extractor: platform.NewGuardedExtractor(pixivplatform.NewExtractor(httpClient), breakerRegistry, "pixiv")},
	)
	ytdlpExtractor := ytdlp.NewExtractor(cfg.YTDLP.BinaryPath, nil)
	extractSvc := extract.NewServiceWithOptions(registry, ytdlpExtractor, guard, cache, []extract.ServiceOption{extract.WithTimeout(cfg.Extraction.Timeout)}, logger)

	// Media services
	downloader := media.NewDownloader(httpClient, cfg.Security.MaxDownloadBytes, cfg.YTDLP.BinaryPath, cfg.Media.DownloadConcurrency, cfg.Media.DownloadConcurrencySocial, logger)
	converter := media.NewConverter(logger)
	merger := media.NewMerger(downloader, cfg.YTDLP.BinaryPath, extractSvc, cfg.Security.MaxOutputBytes, cfg.Security.MaxDuration, logger)
	merger.SetWorkspaceTTL(cfg.Media.WorkspaceTTL)

	depStatus := map[string]string{
		"yt_dlp":  dependencyStatus(cfg.YTDLP.BinaryPath, "yt-dlp", "yt-dlp.exe"),
		"ffmpeg":  dependencyStatus("ffmpeg", "ffmpeg.exe"),
		"ffprobe": dependencyStatus("ffprobe", "ffprobe.exe"),
		"got":     "native",
	}

	return &deps{
		logger:          logger,
		extractSvc:      extractSvc,
		downloader:      downloader,
		merger:          merger,
		mergerConcrete:  merger,
		converter:       converter,
		jobManager:      jobManager,
		artifactStore:   artifactStore,
		guard:           guard,
		httpClient:      httpClient,
		cache:           cache,
		depStatus:       depStatus,
		usageSvc:        usageSvc,
		hybridStats:     hybridStats,
		dbPool:          dbPool,
		availabilitySvc: availabilitySvc,
	}, nil
}

func main() {
	loadDotEnv()
	versionFlag := flag.Bool("version", false, "Print version and exit")
	flag.Parse()

	if *versionFlag {
		fmt.Printf("Fetchmoona v%s\n", Version)
		os.Exit(0)
	}

	cfg, err := config.LoadFromEnv()
	if err != nil {
		log.Fatal(err)
	}

	d, err := buildDependencies(cfg)
	if err != nil {
		log.Fatal(err)
	}
	if cfg.Security.RequireAPIKey && (d.usageSvc == nil || !d.usageSvc.Enabled()) {
		log.Fatal("FETCHMOONA_REQUIRE_API_KEY=true requires core usage database schema and DATABASE_URL")
	}

	// Initialize ConfigService if ENABLE_DB_CONFIG=true
	if strings.ToLower(strings.TrimSpace(os.Getenv("ENABLE_DB_CONFIG"))) == "true" {
		if d.usageSvc == nil || !d.usageSvc.Enabled() {
			log.Fatal("ENABLE_DB_CONFIG=true requires DATABASE_URL to be set")
		}
		cfgSvc := config.NewConfigService(d.usageSvc.Pool(), d.logger)
		if err := validateRequiredConfigs(cfgSvc); err != nil {
			log.Fatal(err)
		}
		d.logger.Info("config_service_enabled", "source", "database")
	}

	server, mediaLimiter, jobLimiter, err := newServer(cfg, d)
	if err != nil {
		log.Fatal(err)
	}

	application := &app{
		server:        server,
		jobManager:    d.jobManager,
		cache:         d.cache,
		merger:        d.mergerConcrete,
		artifactStore: d.artifactStore,
		usageSvc:      d.usageSvc,
		hybridStats:   d.hybridStats,
		dbPool:        d.dbPool,
		mediaLimiter:  mediaLimiter,
		jobLimiter:    jobLimiter,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		d.logger.Info("server_starting", "version", Version, "addr", cfg.HTTP.Addr)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			d.logger.Error("server_stopped", "error", err)
			stop()
		}
	}()

	// Production entrypoint: the backend owns bot lifecycle unless explicitly disabled.
	botEnabled, botRequired := resolveBotMode()
	if botEnabled {
		botCfg, err := botconfig.Load()
		if err != nil {
			if botRequired {
				log.Fatal(err)
			}
			d.logger.Warn("bot_disabled", "reason", err)
		} else if strings.TrimSpace(botCfg.DatabaseURL) == "" {
			if botRequired {
				log.Fatal("telegram bot requires DATABASE_URL when bot mode is enabled")
			}
			d.logger.Warn("bot_disabled", "reason", "DATABASE_URL missing for bot runtime")
		} else {
			botRuntime, err := botapp.NewRuntime(ctx, botCfg)
			if err != nil {
				if botRequired || botapp.IsPermanentStartError(err) {
					log.Fatal(err)
				}
				d.logger.Warn("bot_disabled", "reason", err)
			} else {
				application.botRuntime = botRuntime
				if botRuntime.DeliveryMode() == botconfig.DeliveryModeWebhook {
					mux := http.NewServeMux()
					mux.Handle(botRuntime.WebhookPath(), http.HandlerFunc(botRuntime.HandleWebhook))
					mux.Handle("/", server.Handler)
					server.Handler = mux
					go func() {
						select {
						case <-ctx.Done():
							return
						case <-time.After(500 * time.Millisecond):
						}
						if err := botRuntime.ConfigureWebhook(); err != nil && ctx.Err() == nil {
							if botapp.IsPermanentStartError(err) {
								d.logger.Error("bot_disabled", "error", err, "reason", "permanent webhook setup failure")
								return
							}
							d.logger.Error("bot_webhook_setup_failed", "error", err)
						}
					}()
				} else {
					go func() {
						for ctx.Err() == nil {
							if err := botRuntime.StartPolling(ctx); err != nil && ctx.Err() == nil {
								if botapp.IsPermanentStartError(err) {
									d.logger.Error("bot_disabled", "error", err, "reason", "permanent startup failure")
									return
								}
								d.logger.Error("bot_stopped", "error", err, "retry_in", "15s")
								select {
								case <-ctx.Done():
									return
								case <-time.After(15 * time.Second):
								}
								continue
							}
							return
						}
					}()
				}
			}
		}
	}

	<-ctx.Done()
	d.logger.Info("shutdown_signal_received")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := application.Shutdown(shutdownCtx); err != nil {
		d.logger.Error("shutdown_error", "error", err)
	}
	d.logger.Info("shutdown_complete")
}

func resolveBotMode() (enabled bool, required bool) {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("FETCHMOONA_RUN_BOT")))
	switch raw {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, false
	case "":
		return strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")) != "", false
	default:
		return strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN")) != "", false
	}
}

func loadDotEnv() {
	files := []string{".env.local", ".env"}
	for _, path := range files {
		if _, err := os.Stat(path); err != nil {
			continue
		}
		values, err := godotenv.Read(path)
		if err != nil {
			continue
		}
		for key, value := range values {
			if _, exists := os.LookupEnv(key); exists {
				continue
			}
			_ = os.Setenv(key, value)
		}
	}
}

func newServer(cfg config.Config, d *deps) (*http.Server, *apimiddleware.RateLimiter, *apimiddleware.RateLimiter, error) {
	logging.PrintStartupBanner(os.Stdout, cfg.HTTP.Addr, d.depStatus, cfg.Logging.Format)
	d.logger.Info("dependency_readiness", "yt_dlp", d.depStatus["yt_dlp"], "ffmpeg", d.depStatus["ffmpeg"], "ffprobe", d.depStatus["ffprobe"])
	d.logger.Info("api_auth_mode", "force_api_key", cfg.Security.RequireAPIKey, "usage_enabled", d.usageSvc != nil && d.usageSvc.Enabled())

	// RouterOptions still consume the in-memory RateLimiter type directly.
	// Keep optional DB-backed route limiting separate in middleware below.
	d.logger.Info("rate_limiter_init", "mode", "in_memory")
	mediaLimiter := apimiddleware.NewRateLimiter(10, 100)
	jobLimiter := apimiddleware.NewRateLimiter(5, 50)
	redisURL := os.Getenv("REDIS_URL")

	// Initialize nonce store (hybrid Redis + in-memory)
	var nonceStore apimiddleware.WebNonceStore
	if os.Getenv("ENABLE_REDIS_NONCE_STORE") == "true" && redisURL != "" {
		d.logger.Info("nonce_store_init", "mode", "hybrid_redis")
		nonceStore = apimiddleware.NewHybridNonceStore(redisURL, 5*time.Minute, d.logger)
	} else {
		d.logger.Info("nonce_store_init", "mode", "in_memory")
		nonceStore = apimiddleware.NewInMemoryNonceStore()
	}

	routerOptions := api.RouterOptions{
		Health: api.HealthOptions{
			Dependencies: d.depStatus,
			Cache:        d.cache,
			TempDir:      runtime.Root(),
			ActiveCount:  d.jobManager.ActiveCount,
			ActiveJobs:   d.jobManager.ActiveJobs,
		},
		Security: api.SecurityOptions{
			Guard:          d.guard,
			MaxOutputBytes: cfg.Security.MaxOutputBytes,
			ProxyMaxBytes:  cfg.Security.ProxyMaxBytes,
		},
		Jobs:                       d.jobManager,
		ArtifactStore:              d.artifactStore,
		OutboundClient:             d.httpClient,
		Usage:                      d.usageSvc,
		Availability:               d.availabilitySvc,
		MediaLimiter:               mediaLimiter,
		JobLimiter:                 jobLimiter,
		ReadyFn:                    func() bool { return true },
		WebSharedSecret:            cfg.Auth.WebSharedSecret,
		WebSignatureMaxAge:         cfg.Auth.WebSignatureMaxAge,
		ProxyResponseHeaderTimeout: cfg.Outbound.ResponseHeaderTimeout,
	}
	if d.hybridStats != nil {
		routerOptions.Stats = d.hybridStats
	}

	baseHandler := api.NewMux(d.logger, d.extractSvc, d.downloader, d.converter, d.merger, routerOptions)

	var handler http.Handler = baseHandler
	handler = apimiddleware.Chain(
		handler,
		apimiddleware.RequestID(),
		apimiddleware.CORS(),
		apimiddleware.ServiceAvailability(apimiddleware.AvailabilityMiddlewareOptions{Service: d.availabilitySvc}),
		apimiddleware.RouteSecurity(apimiddleware.RouteSecurityOptions{
			APIKeyRequirement: d.usageSvc,
			APIKeyValidator:   d.usageSvc,
			ForceAPIKey:       cfg.Security.RequireAPIKey,
			WebTrust: apimiddleware.WebTrustConfig{
				SharedSecret: cfg.Auth.WebSharedSecret,
				MaxAge:       cfg.Auth.WebSignatureMaxAge,
				NonceStore:   nonceStore,
			},
		}),
		apimiddleware.DBRateLimit(apimiddleware.NewDBRateLimiter(apimiddleware.DBRateLimitConfig{
			Provider: apimiddleware.NewDBRateLimitProviderFunc(func(ctx context.Context) ([]apimiddleware.DBRateLimitRule, error) {
				rules, err := d.usageSvc.RateLimitRules(ctx)
				if err != nil {
					return nil, err
				}
				out := make([]apimiddleware.DBRateLimitRule, 0, len(rules))
				for _, rule := range rules {
					out = append(out, apimiddleware.DBRateLimitRule{
						Channel:       rule.Channel,
						ID:            rule.ID,
						RoutePattern:  rule.RoutePattern,
						RoleName:      rule.RoleName,
						MaxRequests:   rule.MaxRequests,
						WindowSeconds: rule.WindowSeconds,
						Active:        rule.Active,
					})
				}
				return out, nil
			}),
			RoleResolver: apimiddleware.NewDBRateLimitRoleResolverFunc(func(ctx context.Context, actorType, userID, apiKeyID string) (string, error) {
				return d.usageSvc.ResolveRateLimitRole(ctx, actorType, userID, apiKeyID)
			}),
		})),
		apimiddleware.Logging(d.logger),
		apimiddleware.Recover(d.logger),
	)

	return &http.Server{
		Addr:         cfg.HTTP.Addr,
		Handler:      handler,
		ReadTimeout:  cfg.HTTP.ReadTimeout,
		WriteTimeout: cfg.HTTP.WriteTimeout,
		IdleTimeout:  cfg.HTTP.IdleTimeout,
	}, mediaLimiter, jobLimiter, nil
}

var requiredConfigKeys = []string{
	"MAX_DOWNLOAD_BYTES",
	"MAX_OUTPUT_BYTES",
	"EXTRACT_TIMEOUT",
	"JOB_TIMEOUT",
}

func validateRequiredConfigs(cfgSvc *config.ConfigService) error {
	var missing []string
	for _, key := range requiredConfigKeys {
		if _, err := cfgSvc.Get(key); err != nil {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("required config keys missing from DB and environment: %s", strings.Join(missing, ", "))
	}
	return nil
}

func dependencyStatus(names ...string) string {
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, err := exec.LookPath(name); err == nil {
			return "ok"
		}
	}
	return "unavailable"
}
