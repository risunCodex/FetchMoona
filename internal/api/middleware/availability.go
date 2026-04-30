package middleware

import (
	"encoding/json"
	"net/http"
	"strings"

	"fetchmoona/internal/availability"
	"fetchmoona/internal/requestctx"
)

type AvailabilityMiddlewareOptions struct {
	Service availability.ServiceReader
}

func ServiceAvailability(options AvailabilityMiddlewareOptions) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if options.Service == nil {
				next.ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/health") || strings.HasPrefix(r.URL.Path, "/healthz") {
				next.ServeHTTP(w, r)
				return
			}

			svc := detectService(r)
			if svc == "" {
				next.ServeHTTP(w, r)
				return
			}
			if options.Service.IsBlocked(r.Context(), svc) {
				writeMaintenanceBlocked(w, svc)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func detectService(r *http.Request) availability.Service {
	path := strings.TrimSpace(r.URL.Path)
	ctx := r.Context()
	if strings.HasPrefix(path, "/api/v1/web/") {
		return availability.ServiceDownaria
	}
	if requestctx.ActorType(ctx) == requestctx.ActorAPIKey {
		return availability.ServiceAPIKey
	}
	return ""
}

func writeMaintenanceBlocked(w http.ResponseWriter, service availability.Service) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success":          false,
		"response_time_ms": 0,
		"error": map[string]any{
			"kind":    "maintenance",
			"code":    "service_unavailable_by_policy",
			"message": "Service temporarily unavailable by policy",
			"detail": map[string]any{
				"service": string(service),
			},
		},
	})
}
