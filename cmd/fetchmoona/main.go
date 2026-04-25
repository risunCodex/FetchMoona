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
	"fetchmoona/internal/runtimepaths"
	"fetchmoona/internal/storage"
)

const Version = "2.1.0"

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

	server, logger, err := newServer(cfg)
	if err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		logger.Info("server_starting", "version", Version, "addr", cfg.HTTP.Addr)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server_stopped", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdownCtx)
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

func newServer(cfg config.Config) (*http.Server, *slog.Logger, error) {
	logger, err := logging.NewLogger(logging.Config{Level: cfg.Logging.Level, Format: cfg.Logging.Format})
	if err != nil {
		return nil, nil, err
	}

	guard, err := outbound.NewGuard(nil, outbound.Options{
		BlockedCIDRs: cfg.Outbound.BlockedCIDRs,
	})
	if err != nil {
		return nil, nil, err
	}

	httpClient := outbound.NewHTTPClient(guard, outbound.HTTPClientOptions{Timeout: cfg.Extraction.Timeout})
	downloadSvc := media.NewDownloader(httpClient, cfg.Security.MaxDownloadBytes, cfg.YTDLP.BinaryPath, logger)
	convertSvc := media.NewConverter(logger)
	twitterClient := twitterplatform.NewClient(httpClient, "")
	twitterExtractor := twitterplatform.NewExtractor(twitterClient)
	tiktokExtractor := tiktokplatform.NewExtractor(nil)
	instagramExtractor := instagramplatform.NewExtractor(httpClient)
	threadsExtractor := threadsplatform.NewExtractor(httpClient)
	facebookExtractor := facebookplatform.NewExtractor(nil)
	pixivExtractor := pixivplatform.NewExtractor(httpClient)
	ytdlpExtractor := ytdlp.NewExtractor(cfg.YTDLP.BinaryPath, nil)
	cache, err := extract.NewFileCache(cfg.Cache.Dir, cfg.Cache.TTL)
	if err != nil {
		return nil, nil, err
	}
	artifactStore, err := storage.NewArtifactStore(cfg.Artifacts.Dir, cfg.Artifacts.TTL, cfg.Artifacts.MaxBytes)
	if err != nil {
		return nil, nil, err
	}
	jobManager, err := storage.NewJobManager(cfg.Jobs.Dir, artifactStore, cfg.Jobs.Timeout)
	if err != nil {
		return nil, nil, err
	}

	registry := extract.NewRegistry(
		extract.Entry{Platform: "twitter", Extractor: twitterExtractor},
		extract.Entry{Platform: "tiktok", Extractor: tiktokExtractor},
		extract.Entry{Platform: "instagram", Extractor: instagramExtractor},
		extract.Entry{Platform: "threads", Extractor: threadsExtractor},
		extract.Entry{Platform: "facebook", Extractor: facebookExtractor},
		extract.Entry{Platform: "pixiv", Extractor: pixivExtractor},
	)
	service := extract.NewService(registry, ytdlpExtractor, guard, cache, logger)
	mergeSvc := media.NewMerger(downloadSvc, cfg.YTDLP.BinaryPath, service, cfg.Security.MaxOutputBytes, cfg.Security.MaxDuration, logger)
	dependencies := map[string]string{
		"yt_dlp":  dependencyStatus(cfg.YTDLP.BinaryPath, "yt-dlp", "yt-dlp.exe"),
		"ffmpeg":  dependencyStatus("ffmpeg", "ffmpeg.exe"),
		"ffprobe": dependencyStatus("ffprobe", "ffprobe.exe"),
		"grab":    "native",
	}
	logging.PrintStartupBanner(os.Stdout, cfg.HTTP.Addr, dependencies, cfg.Logging.Format)
	logger.Info("dependency_readiness", "yt_dlp", dependencies["yt_dlp"], "ffmpeg", dependencies["ffmpeg"], "ffprobe", dependencies["ffprobe"], "grab", dependencies["grab"])

	baseHandler := api.NewMux(logger, service, downloadSvc, convertSvc, mergeSvc, api.RouterOptions{Health: api.HealthOptions{Dependencies: dependencies, Cache: cache, TempDir: runtimepaths.Root(), ActiveJobs: jobManager.ActiveCount}, Security: api.SecurityOptions{Guard: guard, MaxOutputBytes: cfg.Security.MaxOutputBytes}, Jobs: jobManager, ArtifactStore: artifactStore, OutboundClient: httpClient})

	// Setup auth routes (new dual authentication)
	handler, mode, err := setupAuthRoutes(cfg, baseHandler)
	if err != nil {
		return nil, nil, err
	}
	handler = apimiddleware.Chain(handler, apimiddleware.RequestID(), apimiddleware.CORS(), apimiddleware.Logging(logger), apimiddleware.Recover(logger))

	switch {
	case mode.EnableJWT && mode.EnableAPIKey:
		logger.Info("auth_enabled", "api_key_v1", "/api/v1/*", "jwt_api", "/api/web/*")
	case mode.EnableJWT:
		logger.Info("auth_enabled", "api_key_v1", "disabled", "jwt_api", "/api/web/*")
	case mode.EnableAPIKey:
		logger.Info("auth_enabled", "api_key_v1", "/api/v1/*", "jwt_api", "disabled")
	default:
		logger.Warn("auth_disabled", "using_public_api", true)
	}

	server := &http.Server{
		Addr:         cfg.HTTP.Addr,
		Handler:      handler,
		ReadTimeout:  cfg.HTTP.ReadTimeout,
		WriteTimeout: cfg.HTTP.WriteTimeout,
		IdleTimeout:  cfg.HTTP.IdleTimeout,
	}
	return server, logger, nil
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
