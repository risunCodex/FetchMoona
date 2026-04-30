package usage

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func buildEventMetadata(event Event) []byte {
	metadata := map[string]any{
		"request_id":         strings.TrimSpace(event.RequestID),
		"channel":            strings.TrimSpace(event.Channel),
		"actor_type":         strings.TrimSpace(event.ActorType),
		"api_key_id":         strings.TrimSpace(event.APIKeyID),
		"route":              strings.TrimSpace(event.Route),
		"platform_requested": strings.TrimSpace(event.PlatformRequested),
		"platform_resolved":  strings.TrimSpace(event.PlatformResolved),
		"cookie_used":        event.CookieUsed,
		"failure_code":       strings.TrimSpace(event.FailureCode),
		"http_status":        event.HTTPStatus,
	}

	for key, value := range event.Metadata {
		metadata[key] = value
	}

	encoded, _ := json.Marshal(metadata)
	return encoded
}

func WriteEvent(ctx context.Context, pool *pgxpool.Pool, event Event) error {
	if pool == nil || strings.TrimSpace(event.Action) == "" {
		return nil
	}

	createdAt := event.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	platform := strings.TrimSpace(firstNonEmpty(event.PlatformResolved, event.PlatformRequested, "unknown"))
	status := statsStatusForEvent(event)

	_, err := pool.Exec(ctx, `
INSERT INTO public.events (
	event_type, platform, user_id, api_key_id, status, duration_ms, file_size, ip_hash, ua_hash, metadata, created_at
) VALUES (
	NULLIF($1,''), NULLIF($2,''), NULLIF($3,'')::uuid, NULLIF($4,'')::uuid, NULLIF($5,''), $6, $7, NULLIF($8,''), NULLIF($9,''), $10, $11
)`,
		strings.TrimSpace(event.Action),
		platform,
		strings.TrimSpace(event.UserID),
		strings.TrimSpace(event.APIKeyID),
		status,
		event.DurationMS,
		maxInt64(event.BytesOut, 0),
		strings.TrimSpace(event.IPHash),
		strings.TrimSpace(event.UAHash),
		buildEventMetadata(event),
		createdAt,
	)
	return err
}
