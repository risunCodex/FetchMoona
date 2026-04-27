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

	"github.com/joho/godotenv"

	api "fetchmoona/internal/api"
	apimiddleware "fetchmoona/internal/api/middleware"
	config "fetchmoona/internal/config"
	extract "fetchmoona/internal/extract"
	logging "fetchmoona/internal/logging"
	"fetchmoona/internal/media"
	"fetchmoona/internal/outbound"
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
)

const Version = "2.2.0"

type app struct {
	server     *http.Server
	jobManager *storage.JobManager
	usageSvc   usage.UsageService
}

func (a *app) Shutdown(ctx context.Context) error {
	var errs []error
	if err := a.server.Shutdown(ctx); err != nil {
		errs = append(errs, fmt.Errorf("server shutdown: %w", err))
	}
	if a.jobManager != nil {
		if err := a.jobManager.Close(); err != nil {
			errs = append(errs, fmt.Errorf("job manager close: %w", err))
		}
	}
	if a.usageSvc != nil {
		a.usageSvc.Close()
	}
	if len(errs) > 0 {
		return fmt.Errorf("shutdown errors: %v", errs)
	}
	return nil
}

// deps holds all initialized services wired together.
type deps struct {
	logger        *slog.Logger
	extractSvc    api.ExtractService
	downloader    api.DownloadService
	merger        api.MergeService
	converter     api.ConvertService
	jobManager    *storage.JobManager
	artifactStore *storage.ArtifactStore
	guard         *outbound.Guard
	httpClient    *outbound.Client
	cache         *extract.FileCache
	depStatus     map[string]string
	usageSvc      usage.UsageService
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

	usageSvc, err := usage.NewService(context.Background(), cfg.Usage.PostgresDSN)
	if err != nil {
		return nil, err
	}

	// Platform extractors
	twitterClient := twitterplatform.NewClient(httpClient, "")
	registry := extract.NewRegistry(
		extract.Entry{Platform: "twitter", Extractor: twitterplatform.NewExtractor(twitterClient)},
		extract.Entry{Platform: "tiktok", Extractor: tiktokplatform.NewExtractor(nil)},
		extract.Entry{Platform: "instagram", Extractor: instagramplatform.NewExtractor(httpClient)},
		extract.Entry{Platform: "threads", Extractor: threadsplatform.NewExtractor(httpClient)},
		extract.Entry{Platform: "facebook", Extractor: facebookplatform.NewExtractor(httpClient.HTTPClient())},
		extract.Entry{Platform: "pixiv", Extractor: pixivplatform.NewExtractor(httpClient)},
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
		logger:        logger,
		extractSvc:    extractSvc,
		downloader:    downloader,
		merger:        merger,
		converter:     converter,
		jobManager:    jobManager,
		artifactStore: artifactStore,
		guard:         guard,
		httpClient:    httpClient,
		cache:         cache,
		depStatus:     depStatus,
		usageSvc:      usageSvc,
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

	server, err := newServer(cfg, d)
	if err != nil {
		log.Fatal(err)
	}

	application := &app{
		server:     server,
		jobManager: d.jobManager,
		usageSvc:   d.usageSvc,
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

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := application.Shutdown(shutdownCtx); err != nil {
		d.logger.Error("shutdown_error", "error", err)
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

func newServer(cfg config.Config, d *deps) (*http.Server, error) {
	logging.PrintStartupBanner(os.Stdout, cfg.HTTP.Addr, d.depStatus, cfg.Logging.Format)
	d.logger.Info("dependency_readiness", "yt_dlp", d.depStatus["yt_dlp"], "ffmpeg", d.depStatus["ffmpeg"], "ffprobe", d.depStatus["ffprobe"])

	baseHandler := api.NewMux(d.logger, d.extractSvc, d.downloader, d.converter, d.merger, api.RouterOptions{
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
		},
		Jobs:                       d.jobManager,
		ArtifactStore:              d.artifactStore,
		OutboundClient:             d.httpClient,
		ReadyFn:                    func() bool { return true },
		Usage:                      d.usageSvc,
		WebSharedSecret:            cfg.Auth.WebSharedSecret,
		WebSignatureMaxAge:         cfg.Auth.WebSignatureMaxAge,
		ProxyResponseHeaderTimeout: cfg.Outbound.ResponseHeaderTimeout,
	})

	handler, _, err := setupAuthRoutes(cfg, baseHandler)
	if err != nil {
		return nil, err
	}
	handler = apimiddleware.Chain(
		handler,
		apimiddleware.RequestID(),
		apimiddleware.CORS(),
		apimiddleware.RouteSecurity(apimiddleware.RouteSecurityOptions{
			APIKeyRequirement: d.usageSvc,
			APIKeyValidator:   d.usageSvc,
			WebTrust: apimiddleware.WebTrustConfig{
				SharedSecret: cfg.Auth.WebSharedSecret,
				MaxAge:       cfg.Auth.WebSignatureMaxAge,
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

	if d.usageSvc.APIKeyRequired(context.Background()) {
		d.logger.Info("api_key_protection_enabled", "api_v1", "/api/v1/*")
	} else {
		d.logger.Warn("api_key_protection_disabled", "api_v1", "/api/v1/*", "setting", "system.settings.fetchmoona.api_key_required")
	}

	return &http.Server{
		Addr:         cfg.HTTP.Addr,
		Handler:      handler,
		ReadTimeout:  cfg.HTTP.ReadTimeout,
		WriteTimeout: cfg.HTTP.WriteTimeout,
		IdleTimeout:  cfg.HTTP.IdleTimeout,
	}, nil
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
