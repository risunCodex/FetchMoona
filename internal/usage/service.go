package usage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrInvalidAPIKey = errors.New("invalid api key")
var ErrCoreSchemaUnavailable = errors.New("core database schema unavailable")

const apiKeyRequiredSettingKey = "fetchmoona.api_key_required"

type Event struct {
	RequestID         string
	Channel           string
	ActorType         string
	UserID            string
	APIKeyID          string
	Action            string
	Route             string
	PlatformRequested string
	PlatformResolved  string
	CookieUsed        bool
	HTTPStatus        int
	Success           bool
	FailureCode       string
	DurationMS        int64
	BytesOut          int64
	IPHash            string
	UAHash            string
	Metadata          map[string]any
	CreatedAt         time.Time
}

type Service struct {
	pool                    *pgxpool.Pool
	settingsMu              sync.RWMutex
	apiKeyRequired          bool
	apiKeyRequiredLoaded    bool
	apiKeyRequiredExpiresAt time.Time
	rateLimitMu             sync.RWMutex
	rateLimitRules          []RateLimitRule
	rateLimitRulesLoaded    bool
	rateLimitRulesExpiresAt time.Time
	userRoleMu              sync.RWMutex
	userRoles               map[string]cachedUserRole
	stop                    chan struct{}
	stopped                 sync.Once
}

type cachedUserRole struct {
	role      string
	expiresAt time.Time
}

type nullService struct{}

func (n *nullService) Close()              {}
func (n *nullService) Enabled() bool       { return false }
func (n *nullService) Pool() *pgxpool.Pool { return nil }
func (n *nullService) ValidateAPIKey(ctx context.Context, rawKey string) (string, string, error) {
	return "", "", ErrInvalidAPIKey
}
func (n *nullService) APIKeyRequired(ctx context.Context) bool            { return false }
func (n *nullService) RecordUsage(ctx context.Context, event Event) error { return nil }
func (n *nullService) RateLimitRules(ctx context.Context) ([]RateLimitRule, error) {
	return nil, nil
}
func (n *nullService) ResolveRateLimitRole(ctx context.Context, actorType, userID, apiKeyID string) (string, error) {
	actorType = strings.TrimSpace(actorType)
	switch actorType {
	case "api_key":
		return "user", nil
	case "user":
		return "user", nil
	default:
		return "public", nil
	}
}

type UsageService interface {
	Close()
	Enabled() bool
	Pool() *pgxpool.Pool
	ValidateAPIKey(ctx context.Context, rawKey string) (apiKeyID, ownerUserID string, err error)
	APIKeyRequired(ctx context.Context) bool
	RecordUsage(ctx context.Context, event Event) error
	RateLimitRules(ctx context.Context) ([]RateLimitRule, error)
	ResolveRateLimitRole(ctx context.Context, actorType, userID, apiKeyID string) (string, error)
}

type RateLimitRule struct {
	Channel       string
	ID            string
	RoutePattern  string
	RoleName      string
	MaxRequests   int
	WindowSeconds int
	Active        bool
}

func NewService(ctx context.Context, dsn string) (UsageService, error) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return &nullService{}, nil
	}

	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse usage dsn: %w", err)
	}

	// Disable prepared statement caching for compatibility with Supabase's transaction-mode pooler.
	// Prepared statements (SQLSTATE 42P05) are not supported in transaction mode.
	config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol

	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("create usage pool: %w", err)
	}

	svc := &Service{pool: pool, userRoles: make(map[string]cachedUserRole), stop: make(chan struct{})}
	if err := svc.ensureSchema(ctx); err != nil {
		pool.Close()
		if errors.Is(err, ErrCoreSchemaUnavailable) {
			return &nullService{}, nil
		}
		return nil, err
	}

	go svc.cleanupExpiredRoles()
	return svc, nil
}

func (s *Service) Close() {
	if s == nil || s.pool == nil {
		return
	}
	s.stopped.Do(func() {
		close(s.stop)
	})
	s.pool.Close()
}

func (s *Service) Enabled() bool {
	return s != nil && s.pool != nil
}

// Pool returns the underlying connection pool. Returns nil if the service is disabled.
func (s *Service) Pool() *pgxpool.Pool {
	if s == nil {
		return nil
	}
	return s.pool
}

func (s *Service) ValidateAPIKey(ctx context.Context, rawKey string) (apiKeyID, ownerUserID string, err error) {
	if !s.Enabled() {
		return "", "", ErrInvalidAPIKey
	}

	key := strings.TrimSpace(rawKey)
	if key == "" {
		return "", "", ErrInvalidAPIKey
	}

	hash := sha256.Sum256([]byte(key))
	keyHash := hex.EncodeToString(hash[:])

	row := s.pool.QueryRow(
		ctx,
		`SELECT id::text, COALESCE(user_id::text, '')
		 FROM public.api_keys
		 WHERE key_hash = $1
		   AND is_active = true
		   AND revoked_at IS NULL
		   AND (expires_at IS NULL OR expires_at > now())
		 LIMIT 1`,
		keyHash,
	)

	if scanErr := row.Scan(&apiKeyID, &ownerUserID); scanErr != nil {
		return "", "", ErrInvalidAPIKey
	}

	_, _ = s.pool.Exec(ctx, `UPDATE public.api_keys SET last_used_at = now() WHERE id::text = $1`, apiKeyID)
	return apiKeyID, ownerUserID, nil
}

func (s *Service) APIKeyRequired(ctx context.Context) bool {
	if !s.Enabled() {
		return false
	}

	now := time.Now()
	s.settingsMu.RLock()
	if s.apiKeyRequiredLoaded && now.Before(s.apiKeyRequiredExpiresAt) {
		required := s.apiKeyRequired
		s.settingsMu.RUnlock()
		return required
	}
	s.settingsMu.RUnlock()

	required, err := s.loadAPIKeyRequired(ctx)
	if err != nil {
		s.settingsMu.RLock()
		if s.apiKeyRequiredLoaded {
			required = s.apiKeyRequired
		} else {
			required = true
		}
		s.settingsMu.RUnlock()
		return required
	}

	s.settingsMu.Lock()
	s.apiKeyRequired = required
	s.apiKeyRequiredLoaded = true
	s.apiKeyRequiredExpiresAt = now.Add(30 * time.Second)
	s.settingsMu.Unlock()
	return required
}

func (s *Service) RateLimitRules(ctx context.Context) ([]RateLimitRule, error) {
	if !s.Enabled() {
		return nil, nil
	}

	now := time.Now()
	s.rateLimitMu.RLock()
	if s.rateLimitRulesLoaded && now.Before(s.rateLimitRulesExpiresAt) {
		cached := cloneRateLimitRules(s.rateLimitRules)
		s.rateLimitMu.RUnlock()
		return cached, nil
	}
	s.rateLimitMu.RUnlock()

	rows, err := s.loadRateLimitRules(ctx)
	if err != nil {
		s.rateLimitMu.RLock()
		if s.rateLimitRulesLoaded {
			cached := cloneRateLimitRules(s.rateLimitRules)
			s.rateLimitMu.RUnlock()
			return cached, nil
		}
		s.rateLimitMu.RUnlock()
		return nil, err
	}

	s.rateLimitMu.Lock()
	s.rateLimitRules = rows
	s.rateLimitRulesLoaded = true
	s.rateLimitRulesExpiresAt = now.Add(15 * time.Second)
	cached := cloneRateLimitRules(rows)
	s.rateLimitMu.Unlock()
	return cached, nil
}

func (s *Service) ResolveRateLimitRole(ctx context.Context, actorType, userID, apiKeyID string) (string, error) {
	actorType = strings.TrimSpace(actorType)
	userID = strings.TrimSpace(userID)
	apiKeyID = strings.TrimSpace(apiKeyID)

	if actorType == "api_key" || apiKeyID != "" {
		if !s.Enabled() || apiKeyID == "" {
			return "user", nil
		}
		cacheKey := "api_key:" + apiKeyID
		return s.resolveRateLimitRoleWithCache(ctx, cacheKey, func(ctx context.Context) (string, error) {
			return s.loadAPIKeyRateLimitRole(ctx, apiKeyID)
		}, "user")
	}
	if actorType != "user" || userID == "" {
		return "public", nil
	}
	if !s.Enabled() {
		return "user", nil
	}

	cacheKey := "user:" + userID
	return s.resolveRateLimitRoleWithCache(ctx, cacheKey, func(ctx context.Context) (string, error) {
		return s.loadUserRateLimitRole(ctx, userID)
	}, "user")
}

func (s *Service) resolveRateLimitRoleWithCache(
	ctx context.Context,
	cacheKey string,
	loader func(context.Context) (string, error),
	fallback string,
) (string, error) {
	now := time.Now()
	s.userRoleMu.RLock()
	if cached, ok := s.userRoles[cacheKey]; ok && now.Before(cached.expiresAt) {
		role := cached.role
		s.userRoleMu.RUnlock()
		return role, nil
	}
	s.userRoleMu.RUnlock()

	resolved, err := loader(ctx)
	if err != nil {
		s.userRoleMu.RLock()
		if cached, ok := s.userRoles[cacheKey]; ok {
			role := cached.role
			s.userRoleMu.RUnlock()
			return role, nil
		}
		s.userRoleMu.RUnlock()
		return fallback, err
	}

	s.userRoleMu.Lock()
	s.userRoles[cacheKey] = cachedUserRole{
		role:      resolved,
		expiresAt: now.Add(30 * time.Second),
	}
	s.userRoleMu.Unlock()
	return resolved, nil
}

func (s *Service) cleanupExpiredRoles() {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			now := time.Now()
			s.userRoleMu.Lock()
			for key, cached := range s.userRoles {
				if now.After(cached.expiresAt) {
					delete(s.userRoles, key)
				}
			}
			s.userRoleMu.Unlock()
		case <-s.stop:
			return
		}
	}
}

func (s *Service) loadUserRateLimitRole(ctx context.Context, userID string) (string, error) {
	var roleRaw string
	var tierRaw string
	err := s.pool.QueryRow(
		ctx,
		`SELECT COALESCE(role::text, ''), COALESCE(tier::text, '')
		 FROM public.users
		 WHERE id::text = $1
		 LIMIT 1`,
		userID,
	).Scan(&roleRaw, &tierRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return "user", nil
	}
	if err != nil {
		return "", err
	}

	return mapRoleTierToRateLimitRole(roleRaw, tierRaw), nil
}

func (s *Service) loadAPIKeyRateLimitRole(ctx context.Context, apiKeyID string) (string, error) {
	var roleRaw string
	var tierRaw string
	err := s.pool.QueryRow(
		ctx,
		`SELECT COALESCE(u.role::text, ''), COALESCE(u.tier::text, '')
		 FROM public.api_keys k
		 JOIN public.users u ON u.id = k.user_id
		 WHERE k.id::text = $1
		   AND k.is_active = true
		   AND k.revoked_at IS NULL
		   AND (k.expires_at IS NULL OR k.expires_at > now())
		 LIMIT 1`,
		apiKeyID,
	).Scan(&roleRaw, &tierRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return "user", nil
	}
	if err != nil {
		return "", err
	}

	return mapRoleTierToRateLimitRole(roleRaw, tierRaw), nil
}

func mapRoleTierToRateLimitRole(roleRaw, tierRaw string) string {
	roleRaw = strings.ToLower(strings.TrimSpace(roleRaw))
	tierRaw = strings.ToLower(strings.TrimSpace(tierRaw))
	if roleRaw == "admin" {
		return "admin"
	}
	switch tierRaw {
	case "premium_plus":
		return "premium_plus"
	case "premium":
		return "premium"
	default:
		return "user"
	}
}

func (s *Service) loadRateLimitRules(ctx context.Context) ([]RateLimitRule, error) {
	rows, err := s.pool.Query(ctx, `
SELECT
	COALESCE(channel, 'api'),
	id::text,
	COALESCE(route_pattern, ''),
	COALESCE(role_name, ''),
	max_requests,
	window_seconds,
	active
FROM public.rate_limit_rules
WHERE active = true
ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	rules := make([]RateLimitRule, 0)
	for rows.Next() {
		var rule RateLimitRule
		if err := rows.Scan(
			&rule.Channel,
			&rule.ID,
			&rule.RoutePattern,
			&rule.RoleName,
			&rule.MaxRequests,
			&rule.WindowSeconds,
			&rule.Active,
		); err != nil {
			return nil, err
		}
		rule.Channel = normalizeRateLimitChannel(rule.Channel)
		if strings.TrimSpace(rule.RoutePattern) == "" || rule.MaxRequests <= 0 || rule.WindowSeconds <= 0 || !rule.Active {
			continue
		}
		rules = append(rules, rule)
	}
	if rows.Err() != nil {
		return nil, rows.Err()
	}
	return rules, nil
}

func normalizeRateLimitChannel(channel string) string {
	switch strings.ToLower(strings.TrimSpace(channel)) {
	case "web":
		return "web"
	case "bot":
		return "bot"
	default:
		return "api"
	}
}

func cloneRateLimitRules(input []RateLimitRule) []RateLimitRule {
	if len(input) == 0 {
		return nil
	}
	out := make([]RateLimitRule, len(input))
	copy(out, input)
	return out
}

func (s *Service) loadAPIKeyRequired(ctx context.Context) (bool, error) {
	var raw string
	err := s.pool.QueryRow(ctx, `SELECT value #>> '{}' FROM public.system_config WHERE key = $1`, apiKeyRequiredSettingKey).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	required, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		return false, nil
	}
	return required, nil
}

func (s *Service) RecordUsage(ctx context.Context, event Event) error {
	if !s.Enabled() {
		return nil
	}

	if strings.TrimSpace(event.Action) == "" {
		return nil
	}

	createdAt := event.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
		event.CreatedAt = createdAt
	}
	day := createdAt.Format("2006-01-02")
	platform := strings.TrimSpace(firstNonEmpty(event.PlatformResolved, event.PlatformRequested, "unknown"))
	accessType := accessTypeForEvent(event)
	extractions, downloads := statCountersForAction(event.Action)
	err := WriteEvent(ctx, s.pool, event)
	if err != nil {
		return err
	}

	_, err = s.pool.Exec(ctx, `
INSERT INTO public.daily_stats (
	date, platform, access_type, extractions, downloads, errors,
	bytes_total, avg_duration_ms, updated_at
) VALUES (
	$1, NULLIF($2,''), NULLIF($3,''), $4, $5, $6, $7, $8, now()
)
ON CONFLICT (date, platform, access_type) DO UPDATE
SET extractions = public.daily_stats.extractions + EXCLUDED.extractions,
	downloads = public.daily_stats.downloads + EXCLUDED.downloads,
	errors = public.daily_stats.errors + EXCLUDED.errors,
	bytes_total = public.daily_stats.bytes_total + EXCLUDED.bytes_total,
	avg_duration_ms = CASE
		WHEN public.daily_stats.avg_duration_ms <= 0 THEN EXCLUDED.avg_duration_ms
		WHEN EXCLUDED.avg_duration_ms <= 0 THEN public.daily_stats.avg_duration_ms
		ELSE ((public.daily_stats.avg_duration_ms * GREATEST(public.daily_stats.extractions + public.daily_stats.downloads + public.daily_stats.errors, 1)) + EXCLUDED.avg_duration_ms) /
			GREATEST(public.daily_stats.extractions + public.daily_stats.downloads + public.daily_stats.errors + EXCLUDED.extractions + EXCLUDED.downloads + EXCLUDED.errors, 1)
	END,
	updated_at = now()`,
		day,
		platform,
		strings.TrimSpace(event.Channel)+":"+accessType,
		extractions,
		downloads,
		boolToInt(!event.Success),
		maxInt64(event.BytesOut, 0),
		normalizeNullableInt(event.DurationMS),
	)
	return err
}

func (s *Service) ensureSchema(ctx context.Context) error {
	// Schema is managed by external migrations.
	// Perform basic connectivity and table existence check.
	if s.pool == nil {
		return nil
	}

	required := []string{"api_keys", "system_config", "rate_limit_rules", "events", "daily_stats"}
	for _, table := range required {
		var exists bool
		err := s.pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT FROM information_schema.tables
				WHERE table_schema = 'public'
				AND table_name = $1
			)
		`, table).Scan(&exists)
		if err != nil {
			return fmt.Errorf("schema check failed for %s: %w", table, err)
		}
		if !exists {
			return fmt.Errorf("%w: required table public.%s not found", ErrCoreSchemaUnavailable, table)
		}
	}

	return nil
}

func boolToInt(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

func maxInt64(value, min int64) int64 {
	if value < min {
		return min
	}
	return value
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func accessTypeForEvent(event Event) string {
	switch strings.TrimSpace(event.ActorType) {
	case "api_key":
		return "api_key"
	case "user":
		return "user"
	default:
		return "guest"
	}
}

func statsStatusForEvent(event Event) string {
	if event.Success {
		return "success"
	}
	if event.HTTPStatus == 401 || event.HTTPStatus == 403 || event.HTTPStatus == 429 {
		return "blocked"
	}
	return "error"
}

func statCountersForAction(action string) (int64, int64) {
	action = strings.TrimSpace(action)
	if strings.Contains(action, "extract") {
		return 1, 0
	}
	if strings.Contains(action, "download") || strings.Contains(action, "merge") || strings.Contains(action, "convert") || strings.Contains(action, "artifact") || strings.Contains(action, "proxy") {
		return 0, 1
	}
	return 0, 0
}

func normalizeNullableInt(value int64) int64 {
	if value <= 0 {
		return 0
	}
	return value
}
