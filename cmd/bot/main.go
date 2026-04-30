package main

import (
	"context"
	"log"

	botconfig "fetchmoona/internal/bot/config"
	"fetchmoona/internal/botapp"
)

func main() {
	// Standalone helper entrypoint for debugging or intentionally separate bot deployments.
	cfg, err := botconfig.Load()
	if err != nil {
		log.Fatal("Failed to load config:", err)
	}

	if cfg.DeliveryMode() == botconfig.DeliveryModeWebhook {
		log.Fatal("cmd/bot only supports polling mode; use cmd/fetchmoona for webhook hosting")
	}

	if err := botapp.Run(context.Background(), cfg); err != nil {
		log.Fatal("Failed to start bot:", err)
	}
}
