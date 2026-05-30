package api

import (
	"context"
	"log/slog"
	"net/http"

	"fetchmoona/internal/cache"
	"fetchmoona/internal/config"
	"fetchmoona/internal/download"
	"fetchmoona/internal/extract"
	"fetchmoona/internal/httpx"
	"fetchmoona/internal/httpx/cookie"
)

// Server holds the HTTP handler and its dependencies.
type Server struct {
	cfg      config.Config
	log      *slog.Logger
	registry *extract.Registry
	engine   *download.Engine
	pool     *cookie.Pool
	cache    *cache.Cache
	client   *httpx.Client
	version  string
}

// NewServer constructs an API server with all dependencies wired in.
func NewServer(cfg config.Config, log *slog.Logger, registry *extract.Registry, engine *download.Engine, pool *cookie.Pool, c *cache.Cache, client *httpx.Client, version string) *Server {
	return &Server{
		cfg:      cfg,
		log:      log,
		registry: registry,
		engine:   engine,
		pool:     pool,
		cache:    c,
		client:   client,
		version:  version,
	}
}

// Handler builds the routed, middleware-wrapped HTTP handler.
// The context is used to control the lifecycle of background goroutines (e.g. rate limiter cleanup).
func (s *Server) Handler(ctx context.Context) http.Handler {
	mux := http.NewServeMux()

	health := newHealthHandler(s.version, s.engine)
	extractH := newExtractHandler(s.registry, s.cache, s.client, s.log)
	downloadH := newDownloadHandler(s.engine, s.log)
	cookieH := newCookieHandler(s.pool, s.log)
	mergeH := newMergeHandler(s.engine, s.log)

	mux.HandleFunc("GET /health", health.handle)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/health", http.StatusFound)
	})

	mux.HandleFunc("POST /api/v1/extract", extractH.handle)

	mux.HandleFunc("POST /api/v1/download", downloadH.start)
	mux.HandleFunc("GET /api/v1/download/{id}", downloadH.status)
	mux.HandleFunc("DELETE /api/v1/download/{id}", downloadH.cancel)
	mux.HandleFunc("GET /api/v1/download/{id}/progress", downloadH.progress)
	mux.HandleFunc("GET /api/v1/download/{id}/file", downloadH.file)

	mux.HandleFunc("POST /api/v1/merge", mergeH.merge)
	mux.HandleFunc("POST /api/v1/convert", mergeH.convert)

	// Cookie management endpoints are internal-only.
	mux.HandleFunc("POST /api/v1/cookies", internalOnly(cookieH.add))
	mux.HandleFunc("GET /api/v1/cookies", internalOnly(cookieH.list))
	mux.HandleFunc("DELETE /api/v1/cookies/{id}", internalOnly(cookieH.remove))

	return Chain(mux,
		Recover(s.log),
		RequestID(),
		Logger(s.log),
		CORS(),
		BodyLimit(s.cfg.BodySizeLimitMB),
		RateLimit(ctx, s.cfg.RateLimitRPM),
	)
}
