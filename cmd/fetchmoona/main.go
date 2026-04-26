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
)

const Version = "2.1.0"

type app struct {
	server     *http.Server
	jobManager *storage.JobManager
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

	httpClient := outbound.NewHTTPClient(guard, outbound.HTTPClientOptions{Timeout: cfg.Extraction.Timeout})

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

	// Platform extractors
	twitterClient := twitterplatform.NewClient(httpClient, "")
	registry := extract.NewRegistry(
		extract.Entry{Platform: "twitter", Extractor: twitterplatform.NewExtractor(twitterClient)},
		extract.Entry{Platform: "tiktok", Extractor: tiktokplatform.NewExtractor(nil)},
		extract.Entry{Platform: "instagram", Extractor: instagramplatform.NewExtractor(httpClient)},
		extract.Entry{Platform: "threads", Extractor: threadsplatform.NewExtractor(httpClient)},
		extract.Entry{Platform: "facebook", Extractor: facebookplatform.NewExtractor(nil)},
		extract.Entry{Platform: "pixiv", Extractor: pixivplatform.NewExtractor(httpClient)},
	)
	ytdlpExtractor := ytdlp.NewExtractor(cfg.YTDLP.BinaryPath, nil)
	extractSvc := extract.NewService(registry, ytdlpExtractor, guard, cache, logger)

	// Media services
	downloader := media.NewDownloader(httpClient, cfg.Security.MaxDownloadBytes, cfg.YTDLP.BinaryPath, logger)
	downloader.SetYTDLPConcurrentFragments(cfg.Media.YTDLPConcurrentFragments)
	converter := media.NewConverter(logger)
	merger := media.NewMerger(downloader, cfg.YTDLP.BinaryPath, extractSvc, cfg.Security.MaxOutputBytes, cfg.Security.MaxDuration, logger)
	merger.SetWorkspaceTTL(cfg.Media.WorkspaceTTL)

	depStatus := map[string]string{
		"yt_dlp":  dependencyStatus(cfg.YTDLP.BinaryPath, "yt-dlp", "yt-dlp.exe"),
		"ffmpeg":  dependencyStatus("ffmpeg", "ffmpeg.exe"),
		"ffprobe": dependencyStatus("ffprobe", "ffprobe.exe"),
		"grab":    "native",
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
	d.logger.Info("dependency_readiness", "yt_dlp", d.depStatus["yt_dlp"], "ffmpeg", d.depStatus["ffmpeg"], "ffprobe", d.depStatus["ffprobe"], "grab", d.depStatus["grab"])

	baseHandler := api.NewMux(d.logger, d.extractSvc, d.downloader, d.converter, d.merger, api.RouterOptions{
		Health: api.HealthOptions{
			Dependencies: d.depStatus,
			Cache:        d.cache,
			TempDir:      runtime.Root(),
			ActiveJobs:   d.jobManager.ActiveCount,
		},
		Security: api.SecurityOptions{
			Guard:          d.guard,
			MaxOutputBytes: cfg.Security.MaxOutputBytes,
		},
		Jobs:           d.jobManager,
		ArtifactStore:  d.artifactStore,
		OutboundClient: d.httpClient,
		ReadyFn:        func() bool { return true },
		MediaLimiter:   apimiddleware.NewRateLimiter(cfg.RateLimit.MediaRPS, cfg.RateLimit.MediaBurst),
		JobLimiter:     apimiddleware.NewRateLimiter(cfg.RateLimit.JobRPS, cfg.RateLimit.JobBurst),
	})

	handler, mode, err := setupAuthRoutes(cfg, baseHandler)
	if err != nil {
		return nil, err
	}
	handler = apimiddleware.Chain(handler, apimiddleware.RequestID(), apimiddleware.CORS(), apimiddleware.Logging(d.logger), apimiddleware.Recover(d.logger))

	if mode.Enabled() {
		d.logger.Info("auth_enabled", "api_v1", "/api/v1/*")
	} else {
		d.logger.Warn("auth_disabled", "using_public_api", "/api/v1/*")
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
