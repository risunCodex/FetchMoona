// Package server owns process configuration, dependency composition, and lifecycle.
package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/accounts"
	"fetchmoona/internal/browser"
	"fetchmoona/internal/downloader"
	"fetchmoona/internal/downloader/engine"
	"fetchmoona/internal/providers/facebook"
	"fetchmoona/internal/providers/instagram"
	"fetchmoona/internal/providers/pinterest"
	"fetchmoona/internal/providers/pixiv"
	"fetchmoona/internal/providers/threads"
	"fetchmoona/internal/providers/tiktok"
	"fetchmoona/internal/providers/twitter"
	"fetchmoona/internal/providers/ytdlp"
	httptransport "fetchmoona/internal/transport/http"
	telegramtransport "fetchmoona/internal/transport/telegram"

	"github.com/joho/godotenv"
	"github.com/lmittmann/tint"
)

const version = "4.0.0"

type Config struct {
	Host, Port, LogLevel, LogFormat                                                            string
	ExtractTimeout, DownloadStaleTimeout                                                       time.Duration
	DownloadConcurrency, MaxConcurrentDownloads, MaxConcurrentPerIP                            int
	DownloadQueueTimeout                                                                       time.Duration
	MaxFileSizeMB, RateLimitRPM, BodySizeLimitMB                                               int
	ShutdownTimeout, TaskTTL                                                                   time.Duration
	MaxTrackedTasks                                                                            int
	DownloadDir                                                                                string
	MinDiskSpaceGB                                                                             int
	DatabaseURL                                                                                string
	DatabaseMaxConns, DatabaseMinConns                                                         int
	AccountsEnabled, AllowRegistration                                                         bool
	AccountLinkCodeTTL                                                                         time.Duration
	AccountTelemetryPepper                                                                     string
	Environment, TelegramBotToken, TelegramWebhookURL, TelegramWebhookSecret, TelegramRedisURL string
	TelegramAdminIDs                                                                           []int64
	TelegramMaxBodyBytes                                                                       int64
	RedisURL                                                                                   string
	RedisMaxConns, RedisMinConns                                                               int
	HMACKeyring                                                                                map[string][]byte
	HMACActiveKID, AllowedOrigin                                                               string
	HMACMaxAge                                                                                 time.Duration
	ReadHeaderTimeout, ReadTimeout, WriteTimeout, IdleTimeout                                  time.Duration
}

func loadHMACKeyring(raw string) (map[string][]byte, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var encoded map[string]string
	if err := json.Unmarshal([]byte(raw), &encoded); err != nil {
		return nil, fmt.Errorf("server: parse HMAC_KEYRING: %w", err)
	}
	keyring := make(map[string][]byte, len(encoded))
	for kid, value := range encoded {
		secret, err := base64.RawURLEncoding.DecodeString(value)
		if err != nil {
			secret, err = base64.URLEncoding.DecodeString(value)
		}
		if err != nil {
			return nil, fmt.Errorf("server: decode HMAC_KEYRING key %q: %w", kid, err)
		}
		keyring[kid] = secret
	}
	return keyring, nil
}

func Load() (Config, error) {
	if err := godotenv.Load(".env"); err != nil && !os.IsNotExist(err) {
		return Config{}, fmt.Errorf("server: load .env: %w", err)
	}
	hmacKeyring, err := loadHMACKeyring(os.Getenv("HMAC_KEYRING"))
	if err != nil {
		return Config{}, err
	}
	cfg := Config{
		Host: envOr("HOST", "127.0.0.1"), Port: envOr("PORT", "8080"), LogLevel: envOr("LOG_LEVEL", "info"), LogFormat: envOr("LOG_FORMAT", "pretty"),
		ExtractTimeout: envDuration("EXTRACT_TIMEOUT", 60*time.Second), DownloadStaleTimeout: envDuration("DOWNLOAD_STALE_TIMEOUT", 100*time.Second), DownloadConcurrency: envIntClamped("DOWNLOAD_CONCURRENCY", 8, 1, 64), MaxConcurrentDownloads: envIntClamped("MAX_CONCURRENT_DOWNLOADS", 20, 1, 100), MaxConcurrentPerIP: envIntClamped("MAX_CONCURRENT_PER_IP", 3, 1, 20), DownloadQueueTimeout: envDuration("DOWNLOAD_QUEUE_TIMEOUT", 10*time.Second), MaxFileSizeMB: envIntClamped("MAX_FILE_SIZE_MB", 892, 0, 10240), RateLimitRPM: envIntClamped("RATE_LIMIT_RPM", 60, 0, 1000), BodySizeLimitMB: envIntClamped("BODY_SIZE_LIMIT_MB", 10, 1, 100), ShutdownTimeout: envDuration("SHUTDOWN_TIMEOUT", 15*time.Second), TaskTTL: envDuration("TASK_TTL", 30*time.Minute), MaxTrackedTasks: envIntClamped("MAX_TRACKED_TASKS", 100, 10, 10000), DownloadDir: strings.TrimSpace(os.Getenv("DOWNLOAD_DIR")), MinDiskSpaceGB: envIntClamped("MIN_DISK_SPACE_GB", 0, 0, 1000),
		DatabaseURL: envOr("DATABASE_URL", ""), DatabaseMaxConns: envIntClamped("DATABASE_MAX_CONNS", 10, 1, 100), DatabaseMinConns: envIntClamped("DATABASE_MIN_CONNS", 0, 0, 100), AccountsEnabled: envBool("ACCOUNTS_ENABLED", false), AllowRegistration: envBool("ALLOW_REGISTRATION", true), AccountLinkCodeTTL: envDuration("ACCOUNT_LINK_CODE_TTL", 10*time.Minute), AccountTelemetryPepper: envOr("ACCOUNT_TELEMETRY_PEPPER", ""),
		Environment: envOr("APP_ENV", ""), TelegramBotToken: envOr("TELEGRAM_BOT_TOKEN", ""), TelegramWebhookURL: envOr("TELEGRAM_WEBHOOK_URL", ""), TelegramWebhookSecret: envOr("TELEGRAM_WEBHOOK_SECRET", ""), TelegramRedisURL: envOr("TELEGRAM_REDIS_URL", ""), TelegramAdminIDs: envInt64List("TELEGRAM_ADMIN_IDS"), TelegramMaxBodyBytes: int64(envIntClamped("TELEGRAM_MAX_BODY_BYTES", 1048576, 1, 4194304)),
		RedisURL: envOr("REDIS_URL", ""), RedisMaxConns: envIntClamped("REDIS_MAX_CONNS", 10, 1, 100), RedisMinConns: envIntClamped("REDIS_MIN_CONNS", 0, 0, 100), HMACKeyring: hmacKeyring, HMACActiveKID: strings.TrimSpace(os.Getenv("HMAC_ACTIVE_KID")), AllowedOrigin: envOr("ALLOWED_ORIGIN", ""), HMACMaxAge: envDuration("HMAC_MAX_AGE", 5*time.Minute), ReadHeaderTimeout: envDuration("READ_HEADER_TIMEOUT", 10*time.Second), ReadTimeout: envDuration("READ_TIMEOUT", 30*time.Second), WriteTimeout: envDuration("WRITE_TIMEOUT", 60*time.Second), IdleTimeout: envDuration("IDLE_TIMEOUT", 60*time.Second),
	}
	if err := ensureHMACKeyring(&cfg); err != nil {
		return Config{}, err
	}
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) Addr() string { return net.JoinHostPort(c.Host, c.Port) }
func ensureHMACKeyring(cfg *Config) error {
	keyringErr := httptransport.ValidateHMACKeyring(cfg.HMACKeyring, cfg.HMACActiveKID)
	if len(cfg.HMACKeyring) > 0 && keyringErr != nil {
		return fmt.Errorf("server: invalid HMAC_KEYRING: %w", keyringErr)
	}
	if len(cfg.HMACKeyring) == 0 && cfg.HMACActiveKID != "" {
		return fmt.Errorf("server: HMAC_ACTIVE_KID requires HMAC_KEYRING")
	}
	if len(cfg.HMACKeyring) == 0 {
		// Auto-generate a runtime HMAC key for BFF ↔ Go communication.
		// Safe because HMAC is only used for same-container Nuxt ↔ Go calls.
		runtimeKey := make([]byte, 32)
		if _, err := rand.Read(runtimeKey); err != nil {
			return fmt.Errorf("server: generate runtime HMAC key: %w", err)
		}
		cfg.HMACKeyring = map[string][]byte{"runtime": runtimeKey}
		cfg.HMACActiveKID = "runtime"
	}
	return nil
}

func (c Config) validate() error {
	keyringErr := httptransport.ValidateHMACKeyring(c.HMACKeyring, c.HMACActiveKID)
	if len(c.HMACKeyring) > 0 && keyringErr != nil {
		return fmt.Errorf("server: invalid HMAC_KEYRING: %w", keyringErr)
	}
	if len(c.HMACKeyring) == 0 && c.HMACActiveKID != "" {
		return fmt.Errorf("server: HMAC_ACTIVE_KID requires HMAC_KEYRING")
	}
	if keyringErr != nil && !isLoopbackBind(c.Host) {
		return fmt.Errorf("server: HMAC_KEYRING and HMAC_ACTIVE_KID are required when HOST=%q is reachable beyond loopback", c.Host)
	}
	if c.AccountsEnabled {
		if c.DatabaseURL == "" {
			return fmt.Errorf("server: DATABASE_URL is required when ACCOUNTS_ENABLED=true")
		}
		if c.AccountTelemetryPepper == "" {
			return fmt.Errorf("server: ACCOUNT_TELEMETRY_PEPPER is required when ACCOUNTS_ENABLED=true")
		}
	}
	if c.DatabaseMinConns > c.DatabaseMaxConns {
		return fmt.Errorf("server: DATABASE_MIN_CONNS must not exceed DATABASE_MAX_CONNS")
	}
	if c.RedisMinConns > c.RedisMaxConns {
		return fmt.Errorf("server: REDIS_MIN_CONNS must not exceed REDIS_MAX_CONNS")
	}
	if c.Environment == telegramtransport.EnvironmentProduction {
		if !c.AccountsEnabled {
			return fmt.Errorf("server: ACCOUNTS_ENABLED=true is required in production")
		}
		if keyringErr != nil {
			return fmt.Errorf("server: HMAC_KEYRING and HMAC_ACTIVE_KID are required in production")
		}
		if c.RedisURL == "" {
			return fmt.Errorf("server: REDIS_URL is required in production")
		}
	}
	if c.TelegramBotToken != "" {
		tg := telegramtransport.Config{Environment: c.Environment, BotToken: c.TelegramBotToken, WebhookURL: c.TelegramWebhookURL, WebhookSecret: c.TelegramWebhookSecret, RedisURL: c.TelegramRedisURL, MaxBodyBytes: c.TelegramMaxBodyBytes, ShutdownTimeout: c.ShutdownTimeout}
		if err := tg.Validate(); err != nil {
			return err
		}
	}
	return nil
}

type Server struct {
	cfg             Config
	log             *slog.Logger
	store           *accounts.Store
	client          *browser.Client
	pool            *browser.Pool
	engine          *engine.Engine
	service         *downloader.Service
	telegram        *telegramtransport.Runtime
	telegramClosers []func()
	http            *http.Server
	readiness       *httptransport.ReadinessDeps
	statFlusher     *accounts.StatFlusher
	closeOnce       sync.Once
}

func New(cfg Config) (*Server, error) {
	if err := ensureHMACKeyring(&cfg); err != nil {
		return nil, err
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	log := newLogger(cfg)
	slog.SetDefault(log)
	startupCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	var store *accounts.Store
	if cfg.AccountsEnabled {
		pool, err := accounts.NewPoolWithConfig(startupCtx, cfg.DatabaseURL, int32(cfg.DatabaseMaxConns), int32(cfg.DatabaseMinConns))
		if err != nil {
			return nil, err
		}
		store, err = accounts.NewStore(pool, accounts.Options{LinkCodeTTL: cfg.AccountLinkCodeTTL, TelemetryPepper: cfg.AccountTelemetryPepper, RegistrationAllowed: cfg.AllowRegistration})
		if err != nil {
			pool.Close()
			return nil, err
		}
		if err = accounts.RunMigrations(startupCtx, pool); err != nil {
			store.Close()
			return nil, err
		}
		coalescer := accounts.NewAPIKeyLastSeenCoalescer(store, accounts.APIKeyCoalescerConfig{})
		store.SetKeyCoalescer(coalescer)
	} else {
		return nil, fmt.Errorf("server: account store is required; set ACCOUNTS_ENABLED=true and DATABASE_URL")
	}
	fail := func(err error) (*Server, error) { store.Close(); return nil, err }
	client := browser.NewClient(browser.WithLogger(log))
	if client == nil {
		return fail(fmt.Errorf("server: initialize browser client"))
	}
	cookiePool := browser.NewPool()
	downloadDir, err := resolveDownloadDir(cfg.DownloadDir)
	if err != nil {
		return fail(err)
	}
	cfg.DownloadDir = downloadDir
	log.Info("server: download directory ready", slog.String("dir", downloadDir))
	engineCfg := engine.DefaultConfig()
	engineCfg.Concurrency = cfg.DownloadConcurrency
	engineCfg.MaxConcurrentDownloads = cfg.MaxConcurrentDownloads
	engineCfg.MaxConcurrentPerIP = cfg.MaxConcurrentPerIP
	engineCfg.QueueTimeout = cfg.DownloadQueueTimeout
	engineCfg.StaleTimeout = cfg.DownloadStaleTimeout
	engineCfg.MinDiskSpaceGB = cfg.MinDiskSpaceGB
	if cfg.MaxFileSizeMB == 0 {
		engineCfg.MaxFileSize = 1<<62 - 1
	} else {
		engineCfg.MaxFileSize = int64(cfg.MaxFileSizeMB) * 1024 * 1024
	}
	eng := engine.NewEngine(client, engineCfg, cfg.DownloadDir)
	registry := downloader.NewRegistry(cfg.ExtractTimeout, twitter.NewExtractor(client, cookiePool), facebook.NewExtractor(client, cookiePool), instagram.NewExtractor(client, cookiePool), tiktok.NewExtractor(client, cookiePool), threads.NewExtractor(client, cookiePool), pixiv.NewExtractor(client, cookiePool), pinterest.NewExtractor(client, cookiePool), ytdlp.NewExtractor(cookiePool, filepath.Join(cfg.DownloadDir, "ytdlp")))
	cache, err := downloader.NewCache(10*time.Minute, 256)
	if err != nil {
		return fail(err)
	}
	service, err := downloader.NewService(downloader.ServiceConfig{Accounts: storeAccountAccess{store}, Registry: registry, Cache: cache, Engine: eng, Browser: client, Idempotency: store})
	if err != nil {
		return fail(err)
	}
	readiness := &httptransport.ReadinessDeps{
		PostgresPinger: store.Ping,
		DownloadDir:    cfg.DownloadDir,
		MinDiskSpaceGB: cfg.MinDiskSpaceGB,
		ExtractorCount: int32(registry.Len()),
		// ffmpeg and yt-dlp are optional at process start so native providers can
		// still serve traffic, but readiness reports them as degraded when absent.
		// (D8: ffmpeg/ytdlp → degraded ok)
		RequireFFmpeg:  false,
		RequireYTDLP:   false,
		HMACConfigured: httptransport.ValidateHMACKeyring(cfg.HMACKeyring, cfg.HMACActiveKID) == nil,
		LoopbackBind:   isLoopbackBind(cfg.Host),
	}
	s := &Server{cfg: cfg, log: log, store: store, client: client, pool: cookiePool, engine: eng, service: service, readiness: readiness}
	var webhook http.Handler
	if cfg.TelegramBotToken != "" {
		runtime, closers, err := s.newTelegram(startupCtx)
		if err != nil {
			return fail(err)
		}
		s.telegram = runtime
		s.telegramClosers = closers
		webhook, err = runtime.Handler()
		if err != nil {
			s.closeTelegram()
			return fail(err)
		}
		s.readiness.BotMode = cfg.Environment
		s.readiness.BotPostgresReady.Store(true)
		if cfg.Environment == telegramtransport.EnvironmentProduction {
			s.readiness.BotRedisReady.Store(true)
		} else {
			// Development guest quota is process-local and does not require Redis.
			s.readiness.BotRedisReady.Store(true)
		}
	}
	httpRuntime, err := httptransport.New(httptransport.Config{AllowedOrigin: cfg.AllowedOrigin, HMACKeyring: cfg.HMACKeyring, HMACActiveKID: cfg.HMACActiveKID, HMACMaxAge: cfg.HMACMaxAge, TelemetryPepper: cfg.AccountTelemetryPepper, RateLimitRPM: cfg.RateLimitRPM, BodySizeLimitMB: cfg.BodySizeLimitMB, TelegramMaxBodyBytes: cfg.TelegramMaxBodyBytes}, log, service, store, cookiePool, version, webhook, s.readiness)
	if err != nil {
		s.closeTelegram()
		return fail(err)
	}
	if store != nil {
		flusher := accounts.NewStatFlusher(store, accounts.StatFlusherConfig{})
		s.statFlusher = flusher
		httpRuntime.SetStatFlusher(flusher)
	}
	s.http = &http.Server{Handler: httpRuntime.Handler(context.Background()), ReadHeaderTimeout: cfg.ReadHeaderTimeout, ReadTimeout: cfg.ReadTimeout, WriteTimeout: cfg.WriteTimeout, IdleTimeout: cfg.IdleTimeout, MaxHeaderBytes: 1 << 20}
	return s, nil
}

type storeAccountAccess struct{ store *accounts.Store }

// Authorize charges only after a downloader operation has completed its
// validation and extraction work. Telegram owns its separate bot quota path;
// browser and public API requests share this canonical post-success charge.
//
// Authenticated users are billed atomically via ConsumeAndWriteUsage so that
// the charge and its usage event succeed or fail together. Guest callers use
// ConsumeGuest.
func (a storeAccountAccess) Authorize(ctx context.Context, p downloader.Principal, operation string) error {
	if p.Channel == "telegram" {
		return nil
	}
	channel := accounts.ChannelWeb
	if p.Channel == "api" {
		channel = accounts.ChannelAPI
	}
	if strings.TrimSpace(p.AccountID) == "" {
		ip := strings.TrimSpace(p.ClientIP)
		if ip == "" {
			return fmt.Errorf("downloader: guest identity is required")
		}
		_, err := a.store.ConsumeGuest(ctx, accounts.GuestConsumeInput{
			Channel:      channel,
			IdentityHash: accounts.HashCredential(string(channel) + ":" + ip),
			Operation:    operation,
		})
		return err
	}
	_, err := a.store.ConsumeAndWriteUsage(ctx, accounts.ConsumeInput{
		UserID:    p.AccountID,
		Channel:   channel,
		Operation: operation,
	}, accounts.UsageEvent{
		UserID:    p.AccountID,
		Channel:   channel,
		Operation: operation,
		Cost:      1,
		Outcome:   accounts.UsageAllowed,
	})
	return err
}

func (s *Server) newTelegram(ctx context.Context) (*telegramtransport.Runtime, []func(), error) {
	var guests telegramtransport.GuestQuotaStore
	var callbacks telegramtransport.CallbackStore
	closers := []func(){}
	if s.cfg.Environment == telegramtransport.EnvironmentProduction {
		g, err := telegramtransport.NewRedisGuestQuotaStore(ctx, s.cfg.TelegramRedisURL, accounts.GuestTelegramQuota)
		if err != nil {
			return nil, nil, err
		}
		guests = g
		closers = append(closers, func() { _ = g.Close() })
		c, err := telegramtransport.NewPostgresCallbackStore(s.store, 10*time.Minute)
		if err != nil {
			for _, closeFn := range closers {
				closeFn()
			}
			return nil, nil, err
		}
		callbacks = c
	} else {
		g, err := telegramtransport.NewDevelopmentGuestQuotaStore(s.cfg.Environment)
		if err != nil {
			return nil, nil, err
		}
		guests = g
		c, err := telegramtransport.NewDevelopmentCallbackStore(s.cfg.Environment, 10*time.Minute)
		if err != nil {
			return nil, nil, err
		}
		callbacks = c
	}
	quota, err := telegramtransport.NewAccountQuotaAdapter(s.store, guests, telegramtransport.WithAdminTelegramIDs(s.cfg.TelegramAdminIDs))
	if err != nil {
		return nil, nil, err
	}
	// Wire durable Telegram update reservations when accounts are
	// enabled. The accounts.Store satisfies the narrow UpdateReserver
	// contract, so no second persistence path is introduced.
	var updateReserver telegramtransport.UpdateReserver
	if s.store != nil {
		updateReserver = telegramUpdateReserverAdapter{store: s.store}
	}
	instanceID := hostnameOrDefault()
	runtime, err := telegramtransport.NewRuntime(telegramtransport.Config{Environment: s.cfg.Environment, BotToken: s.cfg.TelegramBotToken, WebhookURL: s.cfg.TelegramWebhookURL, WebhookSecret: s.cfg.TelegramWebhookSecret, RedisURL: s.cfg.TelegramRedisURL, AdminUserIDs: s.cfg.TelegramAdminIDs, MaxBodyBytes: s.cfg.TelegramMaxBodyBytes, ShutdownTimeout: s.cfg.ShutdownTimeout}, telegramtransport.Dependencies{Accounts: quota, Downloader: s.service, Callbacks: callbacks, Ready: &s.readiness.BotTelegramReachable, UpdateReserver: updateReserver, InstanceID: instanceID, UpdateLeaseTTL: telegramtransport.DefaultTelegramUpdateLeaseTTL})
	if err != nil {
		for _, closeFn := range closers {
			closeFn()
		}
		return nil, nil, err
	}
	// Sync Telegram command menu on every start so deploy always updates it.
	if syncErr := runtime.SyncCommandMenu(ctx); syncErr != nil {
		s.log.Warn("telegram: sync command menu", slog.String("error", syncErr.Error()))
	}
	return runtime, closers, nil
}

func (s *Server) closeTelegram() {
	for i := len(s.telegramClosers) - 1; i >= 0; i-- {
		s.telegramClosers[i]()
	}
	s.telegramClosers = nil
}
func newLogger(cfg Config) *slog.Logger {
	level := slog.LevelInfo
	switch strings.ToLower(cfg.LogLevel) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	opts := &slog.HandlerOptions{Level: level}
	if cfg.LogFormat == "json" {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(tint.NewHandler(os.Stdout, &tint.Options{Level: level, TimeFormat: time.Kitchen}))
}
func isLoopbackBind(host string) bool {
	if host == "" || host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
func splitCommaSeparated(value string) []string {
	var values []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			values = append(values, item)
		}
	}
	return values
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
// telegramUpdateReserverAdapter narrows the accounts.Store to the
// telegram.UpdateReserver contract used by the webhook ingress. Method
// promotion keeps the durable reservation logic in the canonical
// accounts package.
type telegramUpdateReserverAdapter struct {
	store *accounts.Store
}

// ReserveTelegramUpdate delegates to accounts.Store.
func (a telegramUpdateReserverAdapter) ReserveTelegramUpdate(ctx context.Context, updateID int64, kind accounts.TelegramUpdateKind, ownerInstance string, leaseTTL time.Duration) (accounts.TelegramUpdateReserveOutcome, error) {
	return a.store.ReserveTelegramUpdate(ctx, updateID, kind, ownerInstance, leaseTTL)
}
// hostnameOrDefault returns a stable per-replica identifier used to
// record ownership on update reservations. It is never user-visible.
func hostnameOrDefault() string {
	if host, err := os.Hostname(); err == nil {
		host = strings.TrimSpace(host)
		if host != "" {
			return "fetchmoona-telegram:" + host
		}
	}
	return "fetchmoona-telegram"
}
// resolveDownloadDir picks an explicit DOWNLOAD_DIR when set, otherwise the first
// writable candidate among /tmp/fetchmoona, OS temp, and ./.fetchmoona.
func resolveDownloadDir(configured string) (string, error) {
	if dir := strings.TrimSpace(configured); dir != "" {
		dir = filepath.Clean(dir)
		if err := ensureWritableDir(dir); err != nil {
			return "", fmt.Errorf("server: DOWNLOAD_DIR %q is not writable: %w", dir, err)
		}
		return dir, nil
	}
	candidates := []string{
		filepath.Join(os.TempDir(), "fetchmoona"),
		filepath.Join(".", ".fetchmoona"),
	}
	// Prefer classic /tmp on Unix when it is distinct from os.TempDir().
	if os.PathSeparator == '/' {
		candidates = append([]string{"/tmp/fetchmoona"}, candidates...)
	}
	seen := make(map[string]struct{}, len(candidates))
	var failed []string
	for _, dir := range candidates {
		dir = filepath.Clean(dir)
		if _, ok := seen[dir]; ok {
			continue
		}
		seen[dir] = struct{}{}
		if err := ensureWritableDir(dir); err != nil {
			failed = append(failed, fmt.Sprintf("%s (%v)", dir, err))
			continue
		}
		return dir, nil
	}
	return "", fmt.Errorf("server: no writable download directory; tried: %s", strings.Join(failed, "; "))
}

func ensureWritableDir(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".write-check-*")
	if err != nil {
		return err
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}
func envBool(k string, d bool) bool {
	v := os.Getenv(k)
	if v == "" {
		return d
	}
	n, e := strconv.ParseBool(v)
	if e != nil {
		return d
	}
	return n
}
func envDuration(k string, d time.Duration) time.Duration {
	v := os.Getenv(k)
	if v == "" {
		return d
	}
	n, e := time.ParseDuration(v)
	if e != nil {
		return d
	}
	return n
}
func envInt64List(key string) []int64 {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return nil
	}
	seen := make(map[int64]struct{})
	ids := make([]int64, 0)
	for _, raw := range strings.Split(value, ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || id <= 0 {
			slog.Warn("server: ignoring invalid Telegram admin ID", "key", key)
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

func envIntClamped(k string, d, min, max int) int {
	v := os.Getenv(k)
	if v == "" {
		return d
	}
	n, e := strconv.Atoi(v)
	if e != nil {
		return d
	}
	if n < min {
		slog.Warn("server: clamping env var", "key", k, "value", n, "min", min)
		return min
	}
	if n > max {
		slog.Warn("server: clamping env var", "key", k, "value", n, "max", max)
		return max
	}
	return n
}
