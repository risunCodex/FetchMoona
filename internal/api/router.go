package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"fetchmoona/internal/accounts"
	"fetchmoona/internal/cache"
	"fetchmoona/internal/config"
	"fetchmoona/internal/download"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/httpx"
	"fetchmoona/internal/httpx/cookie"
)

// Server holds the HTTP handler and its dependencies.
type Server struct {
	cfg            config.Config
	log            *slog.Logger
	registry       *extract.Registry
	engine         *download.Engine
	pool           *cookie.Pool
	cache          *cache.Cache
	client         *httpx.Client
	version        string
	accountStore   accounts.Repository
	circuitBreaker *CircuitBreaker
	healthSvc      *healthService
}

// NewServer constructs an API server with all dependencies wired in. The
// optional account store is required when AccountsEnabled is true; main opens
// it before constructing the server so startup failures remain fail-closed.
func NewServer(cfg config.Config, log *slog.Logger, registry *extract.Registry, engine *download.Engine, pool *cookie.Pool, c *cache.Cache, client *httpx.Client, version string, accountStores ...accounts.Repository) *Server {
	var accountStore accounts.Repository
	if len(accountStores) > 0 {
		accountStore = accountStores[0]
	}
	extractorCount := int32(0)
	if registry != nil {
		extractorCount = int32(registry.Len())
	}
	healthDeps := &ReadinessDeps{
		DownloadDir:    cfg.DownloadDir,
		MinDiskSpaceGB: cfg.MinDiskSpaceGB,
		ExtractorCount: extractorCount,
	}
	return &Server{
		cfg:            cfg,
		log:            log,
		registry:       registry,
		engine:         engine,
		pool:           pool,
		cache:          c,
		client:         client,
		version:        version,
		accountStore:   accountStore,
		circuitBreaker: NewCircuitBreaker(),
		healthSvc:      newHealthService(version, engine, healthDeps, log),
	}
}

// Handler builds the separated programmatic, Nuxt, and root ingress handlers.
func (s *Server) Handler(ctx context.Context) http.Handler {
	healthSvc := s.healthSvc
	extractH := newExtractHandler(s.registry, s.cache, s.client, s.log, s.circuitBreaker)
	downloadH := newDownloadHandler(s.engine, s.log, s.cfg.HMACSecret)
	cookieH := newCookieHandler(s.pool, s.log)
	mergeH := newMergeHandler(s.engine, s.log)
	internalAuth := NewAuthSystem(ctx, s.cfg, s.log)
	if s.accountStore == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			WriteError(w, http.StatusServiceUnavailable, "account_unavailable", "account service unavailable", 0)
		})
	}

	billing := newAccountBilling(s.accountStore, s.log, s.cfg.AccountTelemetryPepper)
	accountKeys := newAccountKeysHandler(s.accountStore, s.log)
	webAccount := newWebAccountHandler(s.accountStore, s.log)

	cacheAwareExtract := func(r *http.Request) bool {
		if !validateBillableExtract(r) {
			return false
		}
		extractH.prepareValidCache(r)
		return true
	}

	// Public programmatic API. These routes intentionally require neither an
	// internal HMAC nor any server-only header; user keys are optional.
	publicMux := http.NewServeMux()
	publicMux.Handle("POST /api/v1/extract", billing.PublicBill("extract", cacheAwareExtract)(TimedHandler(extractH.handle)))
	publicMux.Handle("POST /api/v1/download", billing.PublicBill("download", validateBillableDownload)(TimedHandler(downloadH.start)))
	publicMux.Handle("GET /api/v1/download/{id}", billing.PublicIdentity()(TimedHandler(downloadH.status)))
	publicMux.Handle("DELETE /api/v1/download/{id}", billing.PublicIdentity()(TimedHandler(downloadH.cancel)))
	publicMux.Handle("GET /api/v1/download/{id}/file", billing.PublicIdentity()(TimedHandler(downloadH.file)))
	publicMux.Handle("POST /api/v1/merge", billing.PublicBill("merge", validateBillableMerge)(TimedHandler(mergeH.merge)))
	publicMux.Handle("POST /api/v1/convert", billing.PublicBill("convert", validateBillableConvert)(TimedHandler(mergeH.convert)))
	publicHandler := Chain(publicMux,
		Recover(s.log),
		RequestID(),
		Logger(s.log),
		Compress(),
		CORS(s.cfg.AllowedOrigin),
		RateLimit(ctx, s.cfg.RateLimitRPM),
		BodyLimit(s.cfg.BodySizeLimitMB),
	)

	// Nuxt ingress owns all server-controlled web and console operations. It
	// deliberately excludes public CORS, guest quotas, and public rate limits.
	nuxtMux := http.NewServeMux()
	nuxtMux.Handle("POST /api/v1/web/extract", billing.WebBill("extract", cacheAwareExtract)(TimedHandler(extractH.handle)))
	nuxtMux.Handle("POST /api/v1/web/download", billing.WebBill("download", validateBillableDownload)(TimedHandler(downloadH.start)))
	nuxtMux.Handle("GET /api/v1/web/download/{id}", TimedHandler(downloadH.status))
	nuxtMux.Handle("DELETE /api/v1/web/download/{id}", TimedHandler(downloadH.cancel))
	nuxtMux.Handle("GET /api/v1/web/download/{id}/file", TimedHandler(downloadH.file))
	nuxtMux.Handle("POST /api/v1/web/merge", billing.WebBill("merge", validateBillableMerge)(TimedHandler(mergeH.merge)))
	nuxtMux.Handle("POST /api/v1/web/convert", billing.WebBill("convert", validateBillableConvert)(TimedHandler(mergeH.convert)))
	nuxtMux.Handle("GET /api/v1/web/account/keys", TrustedWebAccount()(TimedHandler(accountKeys.list)))
	nuxtMux.Handle("POST /api/v1/web/account/keys", TrustedWebAccount()(TimedHandler(accountKeys.create)))
	nuxtMux.Handle("POST /api/v1/web/account/keys/{id}/rotate", TrustedWebAccount()(TimedHandler(accountKeys.rotate)))
	nuxtMux.Handle("DELETE /api/v1/web/account/keys/{id}", TrustedWebAccount()(TimedHandler(accountKeys.revoke)))
	nuxtMux.Handle("GET /api/v1/web/account/usage", TrustedWebAccount()(TimedHandler(webAccount.usage)))
	nuxtMux.Handle("GET /api/v1/web/account/activity", TrustedWebAccount()(TimedHandler(webAccount.activity)))
	nuxtMux.Handle("POST /api/v1/web/account/telegram/link-code", TrustedWebAccount()(TimedHandler(webAccount.issueTelegramLinkCode)))
	nuxtMux.Handle("DELETE /api/v1/web/account/telegram/link", TrustedWebAccount()(TimedHandler(webAccount.unlinkTelegram)))

	// Internal operator runtime monitoring — gated behind HMAC + operator role.
	if s.accountStore != nil {
		if rtStore, ok := s.accountStore.(accounts.RuntimeTaskStore); ok {
			opRuntime := newOperatorRuntimeHandler(rtStore, s.log)
			nuxtMux.Handle("GET /api/v1/internal/operator/runtime/tasks", InternalOperatorAuth()(TimedHandler(opRuntime.listTasks)))
			nuxtMux.Handle("GET /api/v1/internal/operator/runtime/events", InternalOperatorAuth()(TimedHandler(opRuntime.listEvents)))
			nuxtMux.Handle("GET /api/v1/internal/operator/runtime/metrics", InternalOperatorAuth()(TimedHandler(opRuntime.metrics)))
			nuxtMux.Handle("GET /api/v1/internal/operator/runtime/health", InternalOperatorAuth()(TimedHandler(opRuntime.health)))
		}
	}
	nuxtHandler := Chain(nuxtMux,
		Recover(s.log),
		RequestID(),
		Logger(s.log),
		Compress(),
		BodyLimit(s.cfg.BodySizeLimitMB),
		internalAuth.InternalHMACAuth(),
	)

	// Root owns health, documented user-key lifecycle operations, and the
	// separate loopback-or-bearer cookie-management boundary.
	rootMux := http.NewServeMux()
	rootMux.HandleFunc("GET /health/live", healthSvc.liveHandler)
	rootMux.HandleFunc("GET /health/ready", healthSvc.readyHandler)
	rootMux.HandleFunc("GET /health", healthSvc.legacyHealthHandler)
	rootMux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/health", http.StatusFound)
	})
	rootMux.Handle("POST /api/v1/auth/keys", billing.PublicIdentity()(TimedHandler(accountKeys.create)))
	rootMux.Handle("GET /api/v1/auth/keys", billing.PublicIdentity()(TimedHandler(accountKeys.list)))
	rootMux.Handle("DELETE /api/v1/auth/keys/{id}", billing.PublicIdentity()(TimedHandler(accountKeys.revoke)))
	rootMux.HandleFunc("POST /api/v1/cookies", internalOnly(TimedHandler(cookieH.add)))
	rootMux.HandleFunc("GET /api/v1/cookies", internalOnly(TimedHandler(cookieH.list)))
	rootMux.HandleFunc("DELETE /api/v1/cookies/{id}", internalOnly(TimedHandler(cookieH.remove)))
	rootMux.HandleFunc("GET /api/v1/openapi.json", openAPIHandler)
	rootHandler := Chain(rootMux,
		Recover(s.log),
		RequestID(),
		Logger(s.log),
		Compress(),
		CORS(s.cfg.AllowedOrigin),
		RateLimit(ctx, s.cfg.RateLimitRPM),
		BodyLimit(s.cfg.BodySizeLimitMB),
	)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/v1/web/"),
			strings.HasPrefix(r.URL.Path, "/api/v1/internal/operator/"):
			nuxtHandler.ServeHTTP(w, r)
		case isPublicMediaRoute(r.URL.Path):
			publicHandler.ServeHTTP(w, r)
		default:
			rootHandler.ServeHTTP(w, r)
		}
	})
}

func isPublicMediaRoute(path string) bool {
	return path == "/api/v1/extract" || path == "/api/v1/download" || strings.HasPrefix(path, "/api/v1/download/") || path == "/api/v1/merge" || path == "/api/v1/convert"
}
