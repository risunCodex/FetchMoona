package telegram

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"fetchmoona/internal/downloader"
)

const (
	fallbackCallbackPrefix = "fallback:"
	qualityCallbackPrefix  = "quality:"
	menuHelpCallback       = "menu_help"
	menuStatusCallback     = "menu_status"
)

var urlRegex = regexp.MustCompile(`https?://[^\s<>"']+`)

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
		if url := firstURL(message.Text); url != "" {
			return d.download(ctx, actor, url)
		}
		return d.sendDefaultMenu(ctx, actor)
	}
}

func (d *CommandDispatcher) dispatchCallback(ctx context.Context, callback CallbackQuery) error {
	if callback.Message == nil {
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(localeFor(callback.From.LanguageCode), copyCallbackInvalid))
	}
	actor := actorFrom(callback.Message.Chat.ID, callback.From)

	switch callback.Data {
	case menuHelpCallback:
		_ = d.messenger.AnswerCallback(ctx, callback.ID, "")
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyHelp))
	case menuStatusCallback:
		_ = d.messenger.AnswerCallback(ctx, callback.ID, "")
		return d.status(ctx, actor)
	}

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
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyCallbackExpired))
	}
	if action.Fallback != nil {
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyFallbackReady))
	}
	if action.Quality == nil {
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyCallbackInvalid))
	}

	_ = d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyProcessing))
	statusID, _ := d.messenger.SendMessageID(ctx, actor.ChatID, localized(actor.Locale, copyDownloading))
	// Fill quality into downloading text if possible.
	if statusID > 0 {
		_ = d.messenger.EditMessage(ctx, actor.ChatID, statusID, fmt.Sprintf(localized(actor.Locale, copyDownloading), action.Quality.Quality))
	}

	account, _, err := d.accounts.Status(ctx, actor)
	if err != nil {
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyDownloadFailed))
		return nil
	}
	principal := downloaderPrincipal(account, actor)
	result, err := d.downloader.Extract(ctx, principal, downloader.ExtractRequest{URL: action.Quality.URL})
	if err != nil || result == nil {
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyExtractFailed))
		return nil
	}
	for _, item := range result.Media {
		if item.Quality == action.Quality.Quality {
			if err := d.downloadItem(ctx, actor, principal, result, item, statusID); err != nil {
				return err
			}
			return nil
		}
	}
	_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyNoFormats))
	return nil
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
	if _, err := d.accounts.LinkIdentity(ctx, actor, code); err != nil {
		return d.messenger.SendMessage(ctx, actor.ChatID, linkErrorMessage(actor.Locale, err))
	}
	return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyLinkSuccess))
}

func (d *CommandDispatcher) unlinkAccount(ctx context.Context, actor Actor) error {
	if err := d.accounts.UnlinkIdentity(ctx, actor); err != nil {
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyStatusUnavailable))
	}
	return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyUnlinkSuccess))
}

func (d *CommandDispatcher) sendDefaultMenu(ctx context.Context, actor Actor) error {
	return d.messenger.SendMenuButtons(ctx, actor.ChatID, localized(actor.Locale, copyDefaultInvalid), []CallbackButton{
		{Text: localized(actor.Locale, copyMenuHelp), CallbackData: menuHelpCallback},
		{Text: localized(actor.Locale, copyMenuStatus), CallbackData: menuStatusCallback},
	})
}

func (d *CommandDispatcher) download(ctx context.Context, actor Actor, rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyLinkUsage))
	}

	statusID, _ := d.messenger.SendMessageID(ctx, actor.ChatID, localized(actor.Locale, copyExtracting))
	_ = d.messenger.EditMessage(ctx, actor.ChatID, statusID, progressText(localized(actor.Locale, copyExtractingSource), 2, 8))

	account, _, err := d.accounts.ReserveLink(ctx, actor)
	if errors.Is(err, ErrQuotaExceeded) {
		return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyQuotaExceeded))
	}
	if err != nil {
		return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyServerBusy))
	}

	principal := downloaderPrincipal(account, actor)
	result, err := d.downloader.Extract(ctx, principal, downloader.ExtractRequest{URL: rawURL})
	if err != nil {
		return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyExtractFailed))
	}
	if result == nil || len(result.Media) == 0 {
		return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyNoFormats))
	}

	_ = d.messenger.EditMessage(ctx, actor.ChatID, statusID, progressText(localized(actor.Locale, copyResolvingMedia), 5, 8))

	// Multi-quality selection with origin URL button, matching legacy callbacks.
	if len(result.Media) > 1 {
		buttons := make([]CallbackButton, 0, len(result.Media))
		seen := make(map[string]struct{}, len(result.Media))
		for _, item := range result.Media {
			quality := strings.TrimSpace(item.Quality)
			if quality == "" {
				buttons = nil
				break
			}
			if _, exists := seen[quality]; exists {
				continue
			}
			seen[quality] = struct{}{}
			token, issueErr := d.callbacks.Issue(ctx, actor.TelegramUserID, CallbackAction{Quality: &QualityAction{URL: rawURL, Quality: quality}})
			if issueErr != nil {
				return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyDownloadFailed))
			}
			buttons = append(buttons, CallbackButton{
				Text:         qualityButtonLabel(quality, item.FileSize),
				CallbackData: qualityCallbackPrefix + token,
			})
		}
		if len(buttons) > 1 && len(buttons) <= telegramAlbumItemLimit {
			preview := extractPreview(actor.Locale, &ResultLike{Title: result.Title, Author: result.Author, Platform: result.Platform})
			text := localized(actor.Locale, copyChooseQuality)
			if preview != "" {
				text = preview + "\n\n" + text
			}
			extras := []URLButton{}
			if strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://") {
				extras = append(extras, URLButton{Text: localized(actor.Locale, copyOriginURL), URL: rawURL})
			}
			if err := d.messenger.SendQualityButtons(ctx, actor.ChatID, text, buttons, extras...); err != nil {
				return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyDownloadFailed))
			}
			_ = d.messenger.DeleteMessage(ctx, actor.ChatID, statusID)
			return nil
		}
	}

	// Single item / direct download path.
	item := result.Media[0]
	return d.downloadItem(ctx, actor, principal, result, item, statusID)
}

func (d *CommandDispatcher) downloadItem(ctx context.Context, actor Actor, principal downloader.Principal, result *downloader.Result, item downloader.MediaItem, statusID int64) error {
	quality := strings.TrimSpace(item.Quality)
	if quality == "" {
		quality = item.Ext
	}
	if quality == "" {
		quality = "media"
	}
	_ = d.messenger.EditMessage(ctx, actor.ChatID, statusID, fmt.Sprintf(localized(actor.Locale, copyDownloading), quality))

	filename := item.Filename
	if filename == "" {
		filename = downloader.BuildFilename(downloader.FilenameConfig{
			Author:   result.Author,
			Title:    result.Title,
			PostID:   result.PostID,
			Platform: result.Platform,
			Ext:      item.Ext,
		})
	}
	artifact, err := d.downloader.DownloadAndWait(ctx, principal, downloader.DownloadRequest{
		URL:       item.URL,
		AudioURL:  item.AudioURL,
		SourceURL: result.SourceURL,
		Filename:  filename,
		Author:    result.Author,
		Title:     result.Title,
		Platform:  result.Platform,
		PostID:    result.PostID,
		Ext:       item.Ext,
	})
	if err != nil {
		return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyDownloadFailed))
	}
	info, err := os.Lstat(artifact.Path)
	if err != nil || !info.Mode().IsRegular() {
		cleanupArtifact(artifact.Path)
		return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyDownloadFailed))
	}
	if info.Size() > telegramDocumentLimit {
		cleanupArtifact(artifact.Path)
		return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyFileTooLarge))
	}
	upload := DocumentUpload{
		Filename:    downloader.SafeFilename(filepath.Base(artifact.Path)),
		ContentType: downloader.MIMEFromExt(filepath.Ext(artifact.Path), "application/octet-stream"),
		SizeBytes:   info.Size(),
		Path:        artifact.Path,
	}
	err = d.messenger.SendDocument(ctx, actor.ChatID, upload)
	cleanupArtifact(artifact.Path)
	if err != nil {
		return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copySendFileFailed))
	}
	_ = d.messenger.DeleteMessage(ctx, actor.ChatID, statusID)
	return nil
}

func (d *CommandDispatcher) editOrSend(ctx context.Context, actor Actor, statusID int64, text string) error {
	if statusID > 0 {
		if err := d.messenger.EditMessage(ctx, actor.ChatID, statusID, text); err == nil {
			return nil
		}
	}
	return d.messenger.SendMessage(ctx, actor.ChatID, text)
}

func downloaderPrincipal(account Account, actor Actor) downloader.Principal {
	return downloader.Principal{
		AccountID: account.ID,
		Channel:   "telegram",
		ClientIP:  fmt.Sprintf("telegram:%d", actor.TelegramUserID),
		Plan:      account.Plan,
		Guest:     account.Plan == "guest",
	}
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
	if !strings.HasPrefix(command, "/") {
		return "", ""
	}
	if len(fields) > 1 {
		argument = strings.TrimSpace(strings.Join(fields[1:], " "))
	}
	return command, argument
}

func firstURL(text string) string {
	return strings.TrimRight(urlRegex.FindString(text), ".,);]")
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
