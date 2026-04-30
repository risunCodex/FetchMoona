package ctxkey

import (
	"context"

	"fetchmoona/internal/bot/models"
)

type contextKey int

const (
	userKey contextKey = iota
)

func WithUser(ctx context.Context, u *models.User) context.Context {
	return context.WithValue(ctx, userKey, u)
}

func UserFromCtx(ctx context.Context) (*models.User, bool) {
	u, ok := ctx.Value(userKey).(*models.User)
	return u, ok
}
