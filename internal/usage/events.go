package usage

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

func WriteEvent(_ context.Context, _ *pgxpool.Pool, _ Event) error {
	return nil
}
