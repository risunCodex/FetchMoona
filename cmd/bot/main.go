package main

import (
	"context"
	"log"

	"fetchmoona/internal/bot/config"
	"fetchmoona/internal/botapp"
)

func main() {
	// Standalone helper entrypoint for debugging or intentionally separate bot deployments.
	cfg, err := config.Load()
	if err != nil {
		log.Fatal("Failed to load config:", err)
	}

	if err := botapp.Run(context.Background(), cfg); err != nil {
		log.Fatal("Failed to start bot:", err)
	}
}
