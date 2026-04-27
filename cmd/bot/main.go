package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"strings"

	"fetchmoona/internal/bot/config"
	"fetchmoona/internal/bot/handlers"
	"fetchmoona/internal/bot/middleware"
	"fetchmoona/internal/bot/services"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal("Failed to load config:", err)
	}

	userSvc := services.NewUserService(cfg)
	dlSvc := services.NewDownloadService(cfg)
	rateSvc := services.NewRateLimitService(cfg)
	refSvc := services.NewReferralService(cfg)
	statsSvc := services.NewStatsService(cfg)

	authMw := middleware.NewAuth(userSvc)

	opts := []bot.Option{
		bot.WithDefaultHandler(middleware.Logging(authMw.Wrap(handlers.DownloadHandler(userSvc, dlSvc, rateSvc)))),
	}

	b, err := bot.New(cfg.TelegramToken, opts...)
	if err != nil {
		log.Fatal("Failed to create bot:", err)
	}

	// User commands
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "start"), middleware.Logging(authMw.Wrap(handlers.StartHandler(userSvc, refSvc))))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "help"), middleware.Logging(authMw.Wrap(handlers.HelpHandler)))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "status"), middleware.Logging(authMw.Wrap(handlers.StatusHandler(userSvc))))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "history"), middleware.Logging(authMw.Wrap(handlers.HistoryHandler(userSvc))))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "refer"), middleware.Logging(authMw.Wrap(handlers.ReferHandler(userSvc, refSvc))))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "redeem"), middleware.Logging(authMw.Wrap(handlers.RedeemHandler(userSvc, refSvc))))

	// Admin commands
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "stats"), middleware.Logging(authMw.Wrap(handlers.StatsHandler(cfg, statsSvc))))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "vip"), middleware.Logging(authMw.Wrap(handlers.VIPHandler(cfg, userSvc))))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "ban"), middleware.Logging(authMw.Wrap(handlers.BanHandler(cfg, userSvc))))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "broadcast"), middleware.Logging(authMw.Wrap(handlers.BroadcastHandler(cfg, userSvc))))

	// Callback and inline handlers
	b.RegisterHandlerMatchFunc(func(update *models.Update) bool {
		return update.CallbackQuery != nil
	}, middleware.Logging(handlers.CallbackHandler(userSvc, dlSvc, rateSvc)))

	b.RegisterHandlerMatchFunc(func(update *models.Update) bool {
		return update.InlineQuery != nil
	}, middleware.Logging(handlers.InlineHandler(dlSvc)))

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	log.Println("Bot started in long polling mode")
	b.Start(ctx)
}

func commandMatch(cfg *config.Config, command string) bot.MatchFunc {
	return func(update *models.Update) bool {
		if update.Message == nil || update.Message.Text == "" {
			return false
		}
		fields := strings.Fields(update.Message.Text)
		if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
			return false
		}
		token := strings.TrimPrefix(fields[0], "/")
		name, mention, _ := strings.Cut(token, "@")
		if name != command {
			return false
		}
		if mention == "" {
			return true
		}
		return strings.EqualFold(mention, cfg.BotUsername)
	}
}
