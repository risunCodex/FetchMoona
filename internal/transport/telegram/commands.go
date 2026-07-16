package telegram

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"fetchmoona/internal/downloader"
)

const (
	fallbackCallbackPrefix = "fallback:"
	qualityCallbackPrefix  = "quality:"
)

// CommandDispatcher routes Telegram messages without exposing shared-core
// internals to transport code.
type CommandDispatcher struct {
	accounts   AccountQuota
	downloader *downloader.Service
	messenger  Messenger
	callbacks  CallbackStore
}

func NewCommandDispatcher(accounts AccountQuota, service *downloader.Service, messenger Messenger, callbacks CallbackStore) (*CommandDispatcher, error) {
	if accounts == nil {
		return nil, fmt.Errorf("telegram: account/quota adapter is required")
	}
	if service == nil {
		return nil, fmt.Errorf("telegram: downloader service is required")
	}
	if messenger == nil {
		return nil, fmt.Errorf("telegram: messenger is required")
	}
	if callbacks == nil {
		return nil, fmt.Errorf("telegram: callback store is required")
	}
	return &CommandDispatcher{accounts: accounts, downloader: service, messenger: messenger, callbacks: callbacks}, nil
}

func (d *CommandDispatcher) DispatchTelegramUpdate(ctx context.Context, update Update) error {
	if err := validateUpdate(update); err != nil {
		return err
	}
	if update.Message != nil {
		return d.dispatchMessage(ctx, *update.Message)
	}
	return d.dispatchCallback(ctx, *update.CallbackQuery)
}

func (d *CommandDispatcher) dispatchMessage(ctx context.Context, message Message) error {
	actor := actorFrom(message.Chat.ID, *message.From)
	command, argument := parseCommand(message.Text)
	switch command {
	case "/start":
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyStart))
	case "/help":
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyHelp))
	case "/status":
		return d.status(ctx, actor)
	case "/link":
		return d.linkAccount(ctx, actor, argument)
	case "/unlink":
		return d.unlinkAccount(ctx, actor)
	case "/dl":
		return d.download(ctx, actor, argument)
	default:
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyUnknown))
	}
}

func (d *CommandDispatcher) dispatchCallback(ctx context.Context, callback CallbackQuery) error {
	actor := actorFrom(callback.Message.Chat.ID, callback.From)
	prefix := ""
	switch {
	case strings.HasPrefix(callback.Data, fallbackCallbackPrefix):
		prefix = fallbackCallbackPrefix
	case strings.HasPrefix(callback.Data, qualityCallbackPrefix):
		prefix = qualityCallbackPrefix
	default:
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyCallbackInvalid))
	}
	action, err := d.callbacks.Consume(ctx, actor.TelegramUserID, strings.TrimPrefix(callback.Data, prefix))
	if err != nil {
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyCallbackInvalid))
	}
	if action.Fallback != nil {
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyFallbackReady))
	}
	if action.Quality == nil {
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyCallbackInvalid))
	}
	account, _, err := d.accounts.Status(ctx, actor)
	if err != nil {
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyLinkFailed))
	}
	principal := downloaderPrincipal(account, actor)
	result, err := d.downloader.Extract(ctx, principal, downloader.ExtractRequest{URL: action.Quality.URL})
	if err != nil {
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyLinkFailed))
	}
	for _, item := range result.Media {
		if item.Quality == action.Quality.Quality {
			if err := d.downloadItem(ctx, actor, principal, result, item); err != nil {
				return err
			}
			return d.messenger.AnswerCallback(ctx, callback.ID, "")
		}
	}
	return d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyCallbackInvalid))
}

func (d *CommandDispatcher) status(ctx context.Context, actor Actor) error {
	account, quota, err := d.accounts.Status(ctx, actor)
	if err != nil {
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyStatusUnavailable))
	}
	if account.Plan == "guest" {
		return d.messenger.SendMessage(ctx, actor.ChatID, statusUnlinkedMessage(actor.Locale, quota))
	}
	return d.messenger.SendMessage(ctx, actor.ChatID, statusLinkedMessage(actor.Locale, account.Plan, quota))
}

func (d *CommandDispatcher) linkAccount(ctx context.Context, actor Actor, code string) error {
	if code == "" {
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyLinkUsage))
	}
	account, err := d.accounts.LinkIdentity(ctx, actor, code)
	if err != nil {
		msg := linkErrorMessage(actor.Locale, err)
		return d.messenger.SendMessage(ctx, actor.ChatID, msg)
	}
	_ = account
	return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyLinkSuccess))
}

func (d *CommandDispatcher) unlinkAccount(ctx context.Context, actor Actor) error {
	if err := d.accounts.UnlinkIdentity(ctx, actor); err != nil {
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyStatusUnavailable))
	}
	return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyUnlinkSuccess))
}

func (d *CommandDispatcher) download(ctx context.Context, actor Actor, rawURL string) error {
	if rawURL == "" {
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyLinkUsage))
	}
	account, _, err := d.accounts.ReserveLink(ctx, actor)
	if errors.Is(err, ErrQuotaExceeded) {
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyQuotaExceeded))
	}
	if err != nil {
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyLinkFailed))
	}
	principal := downloaderPrincipal(account, actor)
	result, err := d.downloader.Extract(ctx, principal, downloader.ExtractRequest{URL: rawURL})
	if err != nil || result == nil || len(result.Media) == 0 {
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyLinkFailed))
	}
	if result.ExtractProfile == downloader.ProfileExternal && len(result.Media) > 1 {
		buttons := make([]CallbackButton, 0, len(result.Media))
		seen := make(map[string]struct{}, len(result.Media))
		for _, item := range result.Media {
			quality := strings.TrimSpace(item.Quality)
			if quality == "" {
				buttons = nil
				break
			}
			if _, exists := seen[quality]; exists {
				buttons = nil
				break
			}
			seen[quality] = struct{}{}
			token, issueErr := d.callbacks.Issue(ctx, actor.TelegramUserID, CallbackAction{Quality: &QualityAction{URL: rawURL, Quality: quality}})
			if issueErr != nil {
				return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyLinkFailed))
			}
			buttons = append(buttons, CallbackButton{Text: quality, CallbackData: qualityCallbackPrefix + token})
		}
		if len(buttons) > 1 && len(buttons) <= telegramAlbumItemLimit {
			return d.messenger.SendQualityButtons(ctx, actor.ChatID, "Choose quality:", buttons)
		}
	}
	for _, item := range result.Media {
		if err := d.downloadItem(ctx, actor, principal, result, item); err != nil {
			return err
		}
	}
	return nil
}

func (d *CommandDispatcher) downloadItem(ctx context.Context, actor Actor, principal downloader.Principal, result *downloader.Result, item downloader.MediaItem) error {
	filename := item.Filename
	if filename == "" {
		filename = downloader.BuildFilename(downloader.FilenameConfig{Author: result.Author, Title: result.Title, PostID: result.PostID, Platform: result.Platform, Ext: item.Ext})
	}
	artifact, err := d.downloader.DownloadAndWait(ctx, principal, downloader.DownloadRequest{URL: item.URL, AudioURL: item.AudioURL, Filename: filename, Author: result.Author, Title: result.Title, Platform: result.Platform, PostID: result.PostID, Ext: item.Ext})
	if err != nil {
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyLinkFailed))
	}
	info, err := os.Lstat(artifact.Path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > telegramDocumentLimit {
		cleanupArtifact(artifact.Path)
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyLinkFailed))
	}
	upload := DocumentUpload{Filename: downloader.SafeFilename(filepath.Base(artifact.Path)), ContentType: downloader.MIMEFromExt(filepath.Ext(artifact.Path), "application/octet-stream"), SizeBytes: info.Size(), Path: artifact.Path}
	err = d.messenger.SendDocument(ctx, actor.ChatID, upload)
	cleanupArtifact(artifact.Path)
	return err
}

func downloaderPrincipal(account Account, actor Actor) downloader.Principal {
	return downloader.Principal{AccountID: account.ID, Channel: "telegram", ClientIP: fmt.Sprintf("telegram:%d", actor.TelegramUserID), Plan: account.Plan, Guest: account.Plan == "guest"}
}

func cleanupArtifact(path string) {
	info, err := os.Lstat(path)
	if err == nil && info.Mode().IsRegular() {
		_ = os.Remove(path)
	}
}

func actorFrom(chatID int64, user User) Actor {
	return Actor{TelegramUserID: user.ID, ChatID: chatID, Locale: localeFor(user.LanguageCode)}
}

func parseCommand(text string) (command, argument string) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return "", ""
	}
	command = strings.ToLower(fields[0])
	if at := strings.IndexByte(command, '@'); at >= 0 {
		command = command[:at]
	}
	if len(fields) > 1 {
		argument = strings.TrimSpace(strings.Join(fields[1:], " "))
	}
	return command, argument
}

func statusLinkedMessage(locale Locale, plan string, quota Quota) string {
	if locale == LocaleIndonesian {
		return fmt.Sprintf("Akun tertaut (\u2060%s). Sisa kuota: %d. Reset: %s.", plan, quota.Remaining, quota.ResetAt.Format("15:04 UTC"))
	}
	return fmt.Sprintf("Linked account (\u2060%s). Quota remaining: %d. Reset: %s.", plan, quota.Remaining, quota.ResetAt.Format("15:04 UTC"))
}

func statusUnlinkedMessage(locale Locale, quota Quota) string {
	if locale == LocaleIndonesian {
		return fmt.Sprintf("Akun tamu. Sisa kuota: %d. Reset: %s. Tautkan dengan /link <kode>.", quota.Remaining, quota.ResetAt.Format("15:04 UTC"))
	}
	return fmt.Sprintf("Guest account. Quota remaining: %d. Reset: %s. Link with /link <code>.", quota.Remaining, quota.ResetAt.Format("15:04 UTC"))
}

func linkErrorMessage(locale Locale, err error) string {
	errStr := err.Error()
	switch {
	case strings.Contains(errStr, "invalid link code"):
		return localized(locale, copyLinkInvalidCode)
	case strings.Contains(errStr, "expired"):
		return localized(locale, copyLinkExpired)
	case strings.Contains(errStr, "already used"):
		return localized(locale, copyLinkReplay)
	case strings.Contains(errStr, "already linked"):
		return localized(locale, copyLinkConflict)
	case strings.Contains(errStr, "banned"):
		return localized(locale, copyLinkUnavailable)
	case strings.Contains(errStr, "unavailable"):
		return localized(locale, copyLinkUnavailable)
	default:
		return localized(locale, copyLinkInvalidCode)
	}
}
