package middleware

import (
	"context"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type DBRateLimitRule struct {
	Channel       string
	ID            string
	RoutePattern  string
	RoleName      string
	MaxRequests   int
	WindowSeconds int
	Active        bool
}

type DBRateLimitProvider interface {
	RateLimitRules(ctx context.Context) ([]DBRateLimitRule, error)
}

type DBRateLimitRoleResolver interface {
	ResolveRateLimitRole(ctx context.Context, actorType, userID, apiKeyID string) (string, error)
}

type dbRateLimitProviderFunc func(ctx context.Context) ([]DBRateLimitRule, error)

func (fn dbRateLimitProviderFunc) RateLimitRules(ctx context.Context) ([]DBRateLimitRule, error) {
	return fn(ctx)
}

func NewDBRateLimitProviderFunc(fn func(ctx context.Context) ([]DBRateLimitRule, error)) DBRateLimitProvider {
	if fn == nil {
		return nil
	}
	return dbRateLimitProviderFunc(fn)
}

type dbRateLimitRoleResolverFunc func(ctx context.Context, actorType, userID, apiKeyID string) (string, error)

func (fn dbRateLimitRoleResolverFunc) ResolveRateLimitRole(ctx context.Context, actorType, userID, apiKeyID string) (string, error) {
	return fn(ctx, actorType, userID, apiKeyID)
}

func NewDBRateLimitRoleResolverFunc(fn func(ctx context.Context, actorType, userID, apiKeyID string) (string, error)) DBRateLimitRoleResolver {
	if fn == nil {
		return nil
	}
	return dbRateLimitRoleResolverFunc(fn)
}

type DBRateLimitConfig struct {
	Provider     DBRateLimitProvider
	RoleResolver DBRateLimitRoleResolver
	Now          func() time.Time
}

type dbLimiterEntry struct {
	channel       string
	ruleKey       string
	routePattern  string
	roleName      string
	maxRequests   int
	windowSeconds int
	limiter       *RateLimiter
}

type DBRateLimiter struct {
	provider      DBRateLimitProvider
	roleResolver  DBRateLimitRoleResolver
	nowFn         func() time.Time
	mu            sync.RWMutex
	entries       []dbLimiterEntry
	lastReloadAt  time.Time
	reloadMinWait time.Duration
}

func NewDBRateLimiter(cfg DBRateLimitConfig) *DBRateLimiter {
	if cfg.Provider == nil {
		return nil
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &DBRateLimiter{
		provider:      cfg.Provider,
		roleResolver:  cfg.RoleResolver,
		nowFn:         nowFn,
		reloadMinWait: 2 * time.Second,
	}
}

func (d *DBRateLimiter) EnsureLoaded(ctx context.Context) error {
	if d == nil {
		return nil
	}
	return d.reload(ctx)
}

func (d *DBRateLimiter) reload(ctx context.Context) error {
	if d == nil || d.provider == nil {
		return nil
	}

	d.mu.RLock()
	prevEntriesSnapshot := make([]dbLimiterEntry, len(d.entries))
	copy(prevEntriesSnapshot, d.entries)
	d.mu.RUnlock()

	prevLimitersByRuleKey := make(map[string]*RateLimiter, len(prevEntriesSnapshot))
	for _, entry := range prevEntriesSnapshot {
		if entry.limiter == nil || entry.ruleKey == "" {
			continue
		}
		if _, exists := prevLimitersByRuleKey[entry.ruleKey]; exists {
			continue
		}
		prevLimitersByRuleKey[entry.ruleKey] = entry.limiter
	}

	rules, err := d.provider.RateLimitRules(ctx)
	if err != nil {
		d.mu.Lock()
		d.lastReloadAt = d.nowFn()
		d.mu.Unlock()
		return err
	}

	nextEntries := make([]dbLimiterEntry, 0, len(rules))
	reusedLimiters := make(map[*RateLimiter]struct{}, len(prevLimitersByRuleKey))
	for _, rule := range rules {
		if !rule.Active || strings.TrimSpace(rule.RoutePattern) == "" || rule.MaxRequests <= 0 || rule.WindowSeconds <= 0 {
			continue
		}
		channel := normalizeRateLimitChannel(rule.Channel)
		routePattern := strings.TrimSpace(rule.RoutePattern)
		roleName := strings.ToLower(strings.TrimSpace(rule.RoleName))
		ruleKey := composeRuleKey(channel, routePattern, roleName, rule.MaxRequests, rule.WindowSeconds)

		limiter := prevLimitersByRuleKey[ruleKey]
		if limiter == nil {
			rate := float64(rule.MaxRequests) / float64(rule.WindowSeconds)
			burst := rule.MaxRequests
			limiter = NewRateLimiter(rate, burst)
			if limiter == nil {
				continue
			}
		} else {
			reusedLimiters[limiter] = struct{}{}
		}
		nextEntries = append(nextEntries, dbLimiterEntry{
			channel:       channel,
			ruleKey:       ruleKey,
			routePattern:  routePattern,
			roleName:      roleName,
			maxRequests:   rule.MaxRequests,
			windowSeconds: rule.WindowSeconds,
			limiter:       limiter,
		})
	}
	sort.SliceStable(nextEntries, func(i, j int) bool {
		left := nextEntries[i]
		right := nextEntries[j]
		leftSpecificRole := left.roleName != ""
		rightSpecificRole := right.roleName != ""
		if leftSpecificRole != rightSpecificRole {
			return leftSpecificRole
		}
		if len(left.routePattern) != len(right.routePattern) {
			return len(left.routePattern) > len(right.routePattern)
		}
		return left.maxRequests < right.maxRequests
	})

	d.mu.Lock()
	d.entries = nextEntries
	d.lastReloadAt = d.nowFn()
	d.mu.Unlock()

	for _, entry := range prevEntriesSnapshot {
		if entry.limiter != nil {
			if _, keep := reusedLimiters[entry.limiter]; keep {
				continue
			}
			entry.limiter.Stop()
		}
	}

	return nil
}

func (d *DBRateLimiter) maybeReload(ctx context.Context) {
	if d == nil {
		return
	}
	d.mu.RLock()
	shouldReload := d.lastReloadAt.IsZero() || d.nowFn().Sub(d.lastReloadAt) >= d.reloadMinWait
	d.mu.RUnlock()
	if !shouldReload {
		return
	}
	_ = d.reload(ctx)
}

func (d *DBRateLimiter) resolveEntry(channel, path, roleName string) *dbLimiterEntry {
	if d == nil {
		return nil
	}
	channel = normalizeRateLimitChannel(channel)
	path = strings.TrimSpace(path)
	roleName = strings.ToLower(strings.TrimSpace(roleName))

	d.mu.RLock()
	defer d.mu.RUnlock()
	for i := range d.entries {
		entry := &d.entries[i]
		if normalizeRateLimitChannel(entry.channel) != channel {
			continue
		}
		if !pathMatchesRoutePattern(path, entry.routePattern) {
			continue
		}
		if !roleMatchesRateLimit(entry.roleName, roleName) {
			continue
		}
		return entry
	}
	return nil
}

func routeRoleFromContext(ctx context.Context, resolver DBRateLimitRoleResolver) string {
	actorType := strings.TrimSpace(ActorTypeFromContext(ctx))
	userID := strings.TrimSpace(UserIDFromContext(ctx))
	apiKeyID := strings.TrimSpace(APIKeyIDFromContext(ctx))
	if resolver != nil {
		resolvedRole, err := resolver.ResolveRateLimitRole(ctx, actorType, userID, apiKeyID)
		if err == nil {
			resolvedRole = strings.ToLower(strings.TrimSpace(resolvedRole))
			if resolvedRole != "" {
				return resolvedRole
			}
		}
	}
	switch actorType {
	case ActorAPIKey:
		return "api_key"
	case ActorUser:
		return "user"
	}
	if apiKeyID != "" {
		return "api_key"
	}
	if userID != "" {
		return "user"
	}
	return "public"
}

func DBRateLimit(limiter *DBRateLimiter) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if limiter == nil {
				next.ServeHTTP(w, r)
				return
			}

			limiter.maybeReload(r.Context())
			roleName := routeRoleFromContext(r.Context(), limiter.roleResolver)
			if roleName == "admin" || roleName == "unlimited" {
				next.ServeHTTP(w, r)
				return
			}
			entry := limiter.resolveEntry(channelFromRequest(r), r.URL.Path, roleName)
			if entry == nil || entry.limiter == nil {
				next.ServeHTTP(w, r)
				return
			}

			key := clientKey(r)
			allowed, wait := entry.limiter.AllowWithRetry(key)
			if !allowed {
				seconds := int(math.Ceil(wait.Seconds()))
				if seconds < 1 {
					seconds = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(seconds))
				http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func composeRuleKey(channel, routePattern, roleName string, maxRequests, windowSeconds int) string {
	return channel + "\x00" + routePattern + "\x00" + roleName + "\x00" + strconv.Itoa(maxRequests) + "\x00" + strconv.Itoa(windowSeconds)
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

func channelFromRequest(r *http.Request) string {
	if r == nil {
		return "api"
	}
	path := strings.TrimSpace(r.URL.Path)
	switch {
	case strings.HasPrefix(path, "/api/v1/web/"):
		return "web"
	case strings.HasPrefix(path, "/bot/"):
		return "bot"
	default:
		return "api"
	}
}

func pathMatchesRoutePattern(path, pattern string) bool {
	path = strings.TrimSpace(path)
	pattern = strings.TrimSpace(pattern)
	if path == "" || pattern == "" {
		return false
	}
	if !strings.HasPrefix(path, pattern) {
		return false
	}
	if len(path) == len(pattern) {
		return true
	}
	if strings.HasSuffix(pattern, "/") {
		return true
	}
	return path[len(pattern)] == '/'
}

func roleMatchesRateLimit(ruleRoleName, actorRoleName string) bool {
	ruleRoleName = strings.ToLower(strings.TrimSpace(ruleRoleName))
	actorRoleName = strings.ToLower(strings.TrimSpace(actorRoleName))
	if ruleRoleName == "" {
		return true
	}
	if ruleRoleName == actorRoleName {
		return true
	}
	switch ruleRoleName {
	case "guest":
		return actorRoleName == "public"
	case "free":
		return actorRoleName == "public" || actorRoleName == "user"
	case "authenticated", "user":
		return actorRoleName == "user" || actorRoleName == "premium" || actorRoleName == "premium_plus"
	case "api_key":
		return actorRoleName == "api_key" || actorRoleName == "user" || actorRoleName == "premium" || actorRoleName == "premium_plus"
	}
	return false
}
