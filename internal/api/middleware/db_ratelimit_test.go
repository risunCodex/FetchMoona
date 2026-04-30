package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type stubDBRateLimitProvider struct {
	rules []DBRateLimitRule
	err   error
}

type stubDBRateLimitRoleResolver struct {
	role string
	err  error
}

func (s *stubDBRateLimitProvider) RateLimitRules(ctx context.Context) ([]DBRateLimitRule, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.rules, nil
}

func (s *stubDBRateLimitRoleResolver) ResolveRateLimitRole(ctx context.Context, actorType, userID, apiKeyID string) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	return s.role, nil
}

func TestDBRateLimiterResolvePrefersRoleAndSpecificPattern(t *testing.T) {
	limiter := NewDBRateLimiter(DBRateLimitConfig{
		Provider: &stubDBRateLimitProvider{
			rules: []DBRateLimitRule{
				{ID: "a", Channel: "api", RoutePattern: "/api/v1", RoleName: "", MaxRequests: 30, WindowSeconds: 60, Active: true},
				{ID: "b", Channel: "api", RoutePattern: "/api/v1/download", RoleName: "", MaxRequests: 20, WindowSeconds: 60, Active: true},
				{ID: "c", Channel: "api", RoutePattern: "/api/v1/download", RoleName: "api_key", MaxRequests: 10, WindowSeconds: 60, Active: true},
			},
		},
	})
	if limiter == nil {
		t.Fatal("NewDBRateLimiter returned nil")
	}
	if err := limiter.reload(context.Background()); err != nil {
		t.Fatalf("reload() error = %v", err)
	}

	entry := limiter.resolveEntry("api", "/api/v1/download", "api_key")
	if entry == nil {
		t.Fatal("resolveEntry(api_key) returned nil")
	}
	if entry.roleName != "api_key" {
		t.Fatalf("roleName = %q, want %q", entry.roleName, "api_key")
	}

	entry = limiter.resolveEntry("api", "/api/v1/download", "public")
	if entry == nil {
		t.Fatal("resolveEntry(public) returned nil")
	}
	if entry.roleName != "" {
		t.Fatalf("roleName = %q, want empty", entry.roleName)
	}
	if entry.routePattern != "/api/v1/download" {
		t.Fatalf("routePattern = %q, want %q", entry.routePattern, "/api/v1/download")
	}
}

func TestDBRateLimitMiddlewareBlocksAfterLimit(t *testing.T) {
	limiter := NewDBRateLimiter(DBRateLimitConfig{
		Provider: &stubDBRateLimitProvider{
			rules: []DBRateLimitRule{
				{ID: "r1", Channel: "api", RoutePattern: "/api/v1/download", RoleName: "public", MaxRequests: 1, WindowSeconds: 60, Active: true},
			},
		},
	})
	if limiter == nil {
		t.Fatal("NewDBRateLimiter returned nil")
	}
	if err := limiter.reload(context.Background()); err != nil {
		t.Fatalf("reload() error = %v", err)
	}

	handler := DBRateLimit(limiter)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	firstReq := httptest.NewRequest(http.MethodGet, "/api/v1/download", nil)
	firstReq.RemoteAddr = "203.0.113.7:1234"
	firstRec := httptest.NewRecorder()
	handler.ServeHTTP(firstRec, firstReq)
	if firstRec.Code != http.StatusOK {
		t.Fatalf("first status = %d, want %d", firstRec.Code, http.StatusOK)
	}

	secondReq := httptest.NewRequest(http.MethodGet, "/api/v1/download", nil)
	secondReq.RemoteAddr = "203.0.113.7:1234"
	secondRec := httptest.NewRecorder()
	handler.ServeHTTP(secondRec, secondReq)
	if secondRec.Code != http.StatusTooManyRequests {
		t.Fatalf("second status = %d, want %d", secondRec.Code, http.StatusTooManyRequests)
	}
	if secondRec.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header")
	}
}

func TestDBRateLimitMiddlewareFailsOpenWhenProviderUnavailable(t *testing.T) {
	base := time.Now()
	limiter := NewDBRateLimiter(DBRateLimitConfig{
		Provider: &stubDBRateLimitProvider{
			err: context.DeadlineExceeded,
		},
		Now: func() time.Time { return base },
	})
	if limiter == nil {
		t.Fatal("NewDBRateLimiter returned nil")
	}

	handler := DBRateLimit(limiter)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/download", nil)
	req.RemoteAddr = "203.0.113.8:1234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
}

func TestPathMatchesRoutePatternHonorsRouteBoundaries(t *testing.T) {
	if !pathMatchesRoutePattern("/api/v1/download", "/api/v1/download") {
		t.Fatal("exact route should match")
	}
	if !pathMatchesRoutePattern("/api/v1/download/file", "/api/v1/download") {
		t.Fatal("nested route should match")
	}
	if pathMatchesRoutePattern("/api/v1/downloads", "/api/v1/download") {
		t.Fatal("prefix without boundary should not match")
	}
	if !pathMatchesRoutePattern("/api/v1/download/file", "/api/v1/download/") {
		t.Fatal("trailing slash pattern should allow prefix style subtree")
	}
}

func TestRoleMatchesRateLimitAliases(t *testing.T) {
	if !roleMatchesRateLimit("guest", "public") {
		t.Fatal("guest should match public")
	}
	if !roleMatchesRateLimit("free", "user") {
		t.Fatal("free should match user")
	}
	if !roleMatchesRateLimit("user", "premium") {
		t.Fatal("user should match premium")
	}
	if !roleMatchesRateLimit("api_key", "api_key") {
		t.Fatal("api_key should match api_key")
	}
	if roleMatchesRateLimit("premium", "public") {
		t.Fatal("premium should not match public")
	}
}

func TestDBRateLimitMiddlewareSkipsAdminRole(t *testing.T) {
	limiter := NewDBRateLimiter(DBRateLimitConfig{
		Provider: &stubDBRateLimitProvider{
			rules: []DBRateLimitRule{
				{ID: "r1", Channel: "api", RoutePattern: "/api/v1", RoleName: "", MaxRequests: 1, WindowSeconds: 60, Active: true},
			},
		},
		RoleResolver: &stubDBRateLimitRoleResolver{role: "admin"},
	})
	if limiter == nil {
		t.Fatal("NewDBRateLimiter returned nil")
	}
	if err := limiter.reload(context.Background()); err != nil {
		t.Fatalf("reload() error = %v", err)
	}

	handler := DBRateLimit(limiter)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/download", nil)
		req.RemoteAddr = "203.0.113.11:1234"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d status = %d, want %d", i+1, rec.Code, http.StatusOK)
		}
	}
}

func TestDBRateLimiterSeparatesChannels(t *testing.T) {
	limiter := NewDBRateLimiter(DBRateLimitConfig{
		Provider: &stubDBRateLimitProvider{
			rules: []DBRateLimitRule{
				{ID: "api", Channel: "api", RoutePattern: "/api/v1/download", RoleName: "public", MaxRequests: 10, WindowSeconds: 60, Active: true},
				{ID: "bot", Channel: "bot", RoutePattern: "/bot/download", RoleName: "user", MaxRequests: 2, WindowSeconds: 60, Active: true},
			},
		},
	})
	if limiter == nil {
		t.Fatal("NewDBRateLimiter returned nil")
	}
	if err := limiter.reload(context.Background()); err != nil {
		t.Fatalf("reload() error = %v", err)
	}

	apiEntry := limiter.resolveEntry("api", "/api/v1/download", "public")
	if apiEntry == nil || apiEntry.channel != "api" {
		t.Fatalf("expected api entry, got %#v", apiEntry)
	}
	botEntry := limiter.resolveEntry("bot", "/bot/download", "user")
	if botEntry == nil || botEntry.channel != "bot" {
		t.Fatalf("expected bot entry, got %#v", botEntry)
	}
	if limiter.resolveEntry("bot", "/api/v1/download", "public") != nil {
		t.Fatal("bot channel should not resolve api route rule")
	}
}
