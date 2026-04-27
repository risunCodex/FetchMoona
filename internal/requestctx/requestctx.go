package requestctx

import (
	"context"
	"strings"
	"time"
)

type contextKey string

const (
	requestIDKey        contextKey = "request_id"
	requestStartedAtKey contextKey = "request_started_at"
	responseStatusKey   contextKey = "response_status"
	responseBytesKey    contextKey = "response_bytes"
	channelKey          contextKey = "identity_channel"
	actorTypeKey        contextKey = "identity_actor_type"
	userIDKey           contextKey = "identity_user_id"
	apiKeyIDKey         contextKey = "identity_api_key_id"
	routeActionKey      contextKey = "identity_route_action"
)

const (
	ChannelAPI = "api"
	ChannelWeb = "web"
)

const (
	ActorAnonymous = "anonymous"
	ActorUser      = "user"
	ActorAPIKey    = "api_key"
)

func WithRequestID(ctx context.Context, requestID string) context.Context {
	return context.WithValue(ctx, requestIDKey, strings.TrimSpace(requestID))
}

func RequestID(ctx context.Context) string {
	value, _ := ctx.Value(requestIDKey).(string)
	return strings.TrimSpace(value)
}

func WithStartedAt(ctx context.Context, startedAt time.Time) context.Context {
	return context.WithValue(ctx, requestStartedAtKey, startedAt)
}

func StartedAt(ctx context.Context) time.Time {
	value, _ := ctx.Value(requestStartedAtKey).(time.Time)
	return value
}

func WithResponseMetrics(ctx context.Context, status int, bytes int64) context.Context {
	ctx = context.WithValue(ctx, responseStatusKey, status)
	return context.WithValue(ctx, responseBytesKey, bytes)
}

func ResponseStatus(ctx context.Context) int {
	value, _ := ctx.Value(responseStatusKey).(int)
	return value
}

func ResponseBytes(ctx context.Context) int64 {
	value, _ := ctx.Value(responseBytesKey).(int64)
	return value
}

func WithChannel(ctx context.Context, channel string) context.Context {
	return context.WithValue(ctx, channelKey, strings.TrimSpace(channel))
}

func Channel(ctx context.Context) string {
	value, _ := ctx.Value(channelKey).(string)
	return strings.TrimSpace(value)
}

func WithActor(ctx context.Context, actorType, userID, apiKeyID string) context.Context {
	ctx = context.WithValue(ctx, actorTypeKey, strings.TrimSpace(actorType))
	ctx = context.WithValue(ctx, userIDKey, strings.TrimSpace(userID))
	return context.WithValue(ctx, apiKeyIDKey, strings.TrimSpace(apiKeyID))
}

func ActorType(ctx context.Context) string {
	value, _ := ctx.Value(actorTypeKey).(string)
	return strings.TrimSpace(value)
}

func UserID(ctx context.Context) string {
	value, _ := ctx.Value(userIDKey).(string)
	return strings.TrimSpace(value)
}

func APIKeyID(ctx context.Context) string {
	value, _ := ctx.Value(apiKeyIDKey).(string)
	return strings.TrimSpace(value)
}

func WithRouteAction(ctx context.Context, action string) context.Context {
	return context.WithValue(ctx, routeActionKey, strings.TrimSpace(action))
}

func RouteAction(ctx context.Context) string {
	value, _ := ctx.Value(routeActionKey).(string)
	return strings.TrimSpace(value)
}
