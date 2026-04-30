package botapp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"strings"
	"time"

	botconfig "fetchmoona/internal/bot/config"
	"fetchmoona/internal/bot/handlers"
	"fetchmoona/internal/bot/middleware"
	"fetchmoona/internal/bot/services"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrPermanentStartFailure = errors.New("permanent bot startup failure")

func Run(ctx context.Context, cfg *botconfig.Config) error {
	if err := cfg.ValidateBotRuntime(); err != nil {
		return fmt.Errorf("%w: %v", ErrPermanentStartFailure, err)
	}

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	userSvc := services.NewUserService(pool)
	dlSvc := services.NewDownloadService(cfg)
	rateSvc := services.NewRateLimitService(cfg)
	refSvc := services.NewReferralService(pool)
	statsSvc := services.NewStatsService(pool)

	authMw := middleware.NewAuth(userSvc)

	opts := []bot.Option{
		bot.WithDefaultHandler(middleware.Logging(authMw.Wrap(handlers.DownloadHandler(userSvc, dlSvc, rateSvc)))),
	}

	b, err := bot.New(cfg.TelegramToken, opts...)
	if err != nil {
		if isPermanentTelegramStartupError(err) {
			return fmt.Errorf("%w: %v", ErrPermanentStartFailure, err)
		}
		return err
	}

	// Long polling only: explicitly clear any webhook left from older deployments
	// before starting getUpdates. Retry up to 3 times with DropPendingUpdates=true.
	var deleteErr error
	for i := 0; i < 3; i++ {
		_, deleteErr = b.DeleteWebhook(ctx, &bot.DeleteWebhookParams{DropPendingUpdates: true})
		if deleteErr == nil {
			slog.Info("bot_webhook_deleted_successfully")
			break
		}
		if isPermanentTelegramStartupError(deleteErr) {
			return fmt.Errorf("%w: %v", ErrPermanentStartFailure, deleteErr)
		}
		if !isIgnorableDeleteWebhookError(deleteErr) {
			slog.Warn("bot_delete_webhook_retry", "attempt", i+1, "error", deleteErr)
			time.Sleep(time.Duration(i+1) * time.Second)
		} else {
			break
		}
	}
	if deleteErr != nil && !isIgnorableDeleteWebhookError(deleteErr) {
		slog.Warn("bot_delete_webhook_failed_continuing", "error", deleteErr)
	}

	b.RegisterHandlerMatchFunc(commandMatch(cfg, "start"), middleware.Logging(authMw.Wrap(handlers.StartHandler(userSvc, refSvc))))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "help"), middleware.Logging(authMw.Wrap(handlers.HelpHandler)))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "status"), middleware.Logging(authMw.Wrap(handlers.StatusHandler(userSvc))))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "history"), middleware.Logging(authMw.Wrap(handlers.HistoryHandler(userSvc))))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "refer"), middleware.Logging(authMw.Wrap(handlers.ReferHandler(userSvc, refSvc))))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "redeem"), middleware.Logging(authMw.Wrap(handlers.RedeemHandler(userSvc, refSvc))))

	b.RegisterHandlerMatchFunc(commandMatch(cfg, "stats"), middleware.Logging(authMw.Wrap(handlers.StatsHandler(cfg, statsSvc))))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "vip"), middleware.Logging(authMw.Wrap(handlers.VIPHandler(cfg, userSvc))))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "ban"), middleware.Logging(authMw.Wrap(handlers.BanHandler(cfg, userSvc))))
	b.RegisterHandlerMatchFunc(commandMatch(cfg, "broadcast"), middleware.Logging(authMw.Wrap(handlers.BroadcastHandler(cfg, userSvc))))

	b.RegisterHandlerMatchFunc(func(update *models.Update) bool {
		return update.CallbackQuery != nil
	}, middleware.Logging(handlers.CallbackHandler(userSvc, dlSvc, rateSvc)))

	b.RegisterHandlerMatchFunc(func(update *models.Update) bool {
		return update.InlineQuery != nil
	}, middleware.Logging(handlers.InlineHandler(dlSvc)))

	log.Println("Bot started in long polling mode")
	b.Start(ctx)
	return nil
}

func IsPermanentStartError(err error) bool {
	return errors.Is(err, ErrPermanentStartFailure)
}

func isPermanentTelegramStartupError(err error) bool {
	message := strings.ToLower(strings.TrimSpace(err.Error()))
	if message == "" {
		return false
	}
	return strings.Contains(message, "not found") || strings.Contains(message, "unauthorized") || strings.Contains(message, "forbidden")
}

func isIgnorableDeleteWebhookError(err error) bool {
	message := strings.ToLower(strings.TrimSpace(err.Error()))
	if message == "" {
		return false
	}
	return strings.Contains(message, "unexpected end of json input") || strings.Contains(message, "decode response body")
}

func commandMatch(cfg *botconfig.Config, command string) bot.MatchFunc {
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
