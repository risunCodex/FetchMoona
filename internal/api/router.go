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
	webAuth := newWebAuthHandler(s.accountStore, s.log)

	cacheAwareExtract := func(r *http.Request) bool {
		if !validateBillableExtract(r) {
			return false
		}
		extractH.prepareValidCache(r)
		return true
	}

	// Public programmatic API at /v1/*. These routes intentionally require neither an
	// internal HMAC nor any server-only header; user keys are optional.
	publicMux := http.NewServeMux()
	publicMux.Handle("POST /v1/extract", billing.PublicBill("extract", cacheAwareExtract)(TimedHandler(extractH.handle)))
	publicMux.Handle("POST /v1/download", billing.PublicBill("download", validateBillableDownload)(TimedHandler(downloadH.start)))
	publicMux.Handle("GET /v1/download/{id}", billing.PublicIdentity()(TimedHandler(downloadH.status)))
	publicMux.Handle("DELETE /v1/download/{id}", billing.PublicIdentity()(TimedHandler(downloadH.cancel)))
	publicMux.Handle("GET /v1/download/{id}/file", billing.PublicIdentity()(TimedHandler(downloadH.file)))
	publicMux.Handle("POST /v1/merge", billing.PublicBill("merge", validateBillableMerge)(TimedHandler(mergeH.merge)))
	publicMux.Handle("POST /v1/convert", billing.PublicBill("convert", validateBillableConvert)(TimedHandler(mergeH.convert)))
	publicMux.Handle("POST /v1/auth/keys", billing.PublicIdentity()(TimedHandler(accountKeys.create)))
	publicMux.Handle("GET /v1/auth/keys", billing.PublicIdentity()(TimedHandler(accountKeys.list)))
	publicMux.Handle("DELETE /v1/auth/keys/{id}", billing.PublicIdentity()(TimedHandler(accountKeys.revoke)))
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
	// All web and operator routes live under /v1/web/* and /v1/internal/operator/*.
	nuxtMux := http.NewServeMux()
	nuxtMux.Handle("POST /v1/web/extract", billing.WebBill("extract", cacheAwareExtract)(TimedHandler(extractH.handle)))
	nuxtMux.Handle("POST /v1/web/download", billing.WebBill("download", validateBillableDownload)(TimedHandler(downloadH.start)))
	nuxtMux.Handle("GET /v1/web/download/{id}", TimedHandler(downloadH.status))
	nuxtMux.Handle("DELETE /v1/web/download/{id}", TimedHandler(downloadH.cancel))
	nuxtMux.Handle("GET /v1/web/download/{id}/file", TimedHandler(downloadH.file))
	nuxtMux.Handle("POST /v1/web/merge", billing.WebBill("merge", validateBillableMerge)(TimedHandler(mergeH.merge)))
	nuxtMux.Handle("POST /v1/web/convert", billing.WebBill("convert", validateBillableConvert)(TimedHandler(mergeH.convert)))
	nuxtMux.Handle("GET /v1/web/account/keys", TrustedWebAccount()(TimedHandler(accountKeys.list)))
	nuxtMux.Handle("POST /v1/web/account/keys", TrustedWebAccount()(TimedHandler(accountKeys.create)))
	nuxtMux.Handle("POST /v1/web/account/keys/{id}/rotate", TrustedWebAccount()(TimedHandler(accountKeys.rotate)))
	nuxtMux.Handle("DELETE /v1/web/account/keys/{id}", TrustedWebAccount()(TimedHandler(accountKeys.revoke)))
	nuxtMux.Handle("GET /v1/web/account/usage", TrustedWebAccount()(TimedHandler(webAccount.usage)))
	nuxtMux.Handle("GET /v1/web/account/activity", TrustedWebAccount()(TimedHandler(webAccount.activity)))
	nuxtMux.Handle("POST /v1/web/account/telegram/link-code", TrustedWebAccount()(TimedHandler(webAccount.issueTelegramLinkCode)))
	nuxtMux.Handle("DELETE /v1/web/account/telegram/link", TrustedWebAccount()(TimedHandler(webAccount.unlinkTelegram)))

	// Web auth (Nuxt HMAC ingress) — register uses TrustedWebAuth (no account ID required),
	// login uses TrustedWebAuth, authenticated routes use TrustedWebAccount.
	nuxtMux.Handle("POST /v1/web/auth/register", TrustedWebAuth()(TimedHandler(webAuth.register)))
	nuxtMux.Handle("POST /v1/web/auth/login", TrustedWebAuth()(TimedHandler(webAuth.login)))
	nuxtMux.Handle("GET /v1/web/auth/me", TrustedWebAccount()(TimedHandler(webAuth.me)))
	nuxtMux.Handle("PATCH /v1/web/auth/profile", TrustedWebAccount()(TimedHandler(webAuth.profile)))
	nuxtMux.Handle("PUT /v1/web/auth/password", TrustedWebAccount()(TimedHandler(webAuth.password)))
	nuxtMux.Handle("POST /v1/web/auth/verify-password", TrustedWebAccount()(TimedHandler(webAuth.verifyPassword)))
	nuxtMux.Handle("GET /v1/web/auth/profile", TrustedWebAccount()(TimedHandler(webAuth.profileGet)))

	// Internal operator runtime monitoring — gated behind HMAC + operator role.
	if s.accountStore != nil {
		if rtStore, ok := s.accountStore.(accounts.RuntimeTaskStore); ok {
			opRuntime := newOperatorRuntimeHandler(rtStore, s.log)
			nuxtMux.Handle("GET /v1/internal/operator/runtime/tasks", InternalOperatorAuth()(TimedHandler(opRuntime.listTasks)))
			nuxtMux.Handle("GET /v1/internal/operator/runtime/events", InternalOperatorAuth()(TimedHandler(opRuntime.listEvents)))
			nuxtMux.Handle("GET /v1/internal/operator/runtime/metrics", InternalOperatorAuth()(TimedHandler(opRuntime.metrics)))
			nuxtMux.Handle("GET /v1/internal/operator/runtime/health", InternalOperatorAuth()(TimedHandler(opRuntime.health)))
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

	// Root owns health and the separate loopback-or-bearer cookie-management boundary.
	rootMux := http.NewServeMux()
	rootMux.HandleFunc("GET /health/live", healthSvc.liveHandler)
	rootMux.HandleFunc("GET /health/ready", healthSvc.readyHandler)
	rootMux.HandleFunc("GET /health", healthSvc.legacyHealthHandler)
	rootMux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/health", http.StatusFound)
	})
	// Cookies moved to /v1/cookies (internal-only, no HMAC — uses INTERNAL_API_KEY).
	rootMux.HandleFunc("POST /v1/cookies", internalOnly(TimedHandler(cookieH.add)))
	rootMux.HandleFunc("GET /v1/cookies", internalOnly(TimedHandler(cookieH.list)))
	rootMux.HandleFunc("DELETE /v1/cookies/{id}", internalOnly(TimedHandler(cookieH.remove)))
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
		case strings.HasPrefix(r.URL.Path, "/v1/cookies"):
			// Internal-only cookie management — no HMAC, uses INTERNAL_API_KEY.
			rootHandler.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/v1/web/"),
			strings.HasPrefix(r.URL.Path, "/v1/internal/operator/"):
			nuxtHandler.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/v1/"):
			publicHandler.ServeHTTP(w, r)
		default:
			rootHandler.ServeHTTP(w, r)
		}
	})
}
