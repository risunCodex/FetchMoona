package main

import (
	"context"
	"fmt"
	"os"

	"fetchmoona/internal/accounts"

	"github.com/joho/godotenv"
)

// main is the canonical fresh-database bootstrap for a Railway/empty-PostgreSQL
// instance. It runs the canonical users schema migration and verifies the result.
//
// Usage:
//
//	export DATABASE_URL=postgres://...
//	go run ./cmd/db-bootstrap
//
// The migration is idempotent: it creates only the 10 active tables with
// their canonical user_id FK references.
func main() {
	ctx := context.Background()

	// Load .env (optional) and .env.production
	if err := godotenv.Load(); err != nil {
		fmt.Fprintf(os.Stderr, "WARN: load .env: %v\n", err)
	}
	if err := godotenv.Load(".env.production"); err != nil {
		fmt.Fprint(os.Stderr, "WARN: .env.production not found — using DATABASE_URL from environment\n")
	}

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		fmt.Fprint(os.Stderr, "ERROR: DATABASE_URL not set\n")
		os.Exit(1)
	}

	store, err := accounts.Open(ctx, dbURL, accounts.Options{
		LinkCodeTTL: 10, // 10 minutes for link code expiry
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERROR: open store: %v\n", err)
		os.Exit(1)
	}
	defer store.Close()

	fmt.Println("\n✓ Canonical fresh database bootstrap complete")
	fmt.Println("Canonical users schema is ready.")
}
