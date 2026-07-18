package telegram

import (
	"context"
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"fetchmoona/internal/downloader"
)

const (
	fallbackCallbackPrefix = "fallback:"
	qualityCallbackPrefix  = "quality:"
	menuHelpCallback       = "menu_help"
	menuStatusCallback     = "menu_status"
	menuLanguageIDCallback = "menu_language_id"
	menuLanguageENCallback = "menu_language_en"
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
	actor = d.resolveActorLocale(ctx, actor)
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
	actor = d.resolveActorLocale(ctx, actor)

	switch callback.Data {
	case menuLanguageIDCallback:
		return d.setLocale(ctx, callback.ID, actor, LocaleIndonesian)
	case menuLanguageENCallback:
		return d.setLocale(ctx, callback.ID, actor, LocaleEnglish)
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
	// Download directly — action.Quality.URL is the alternative quality media URL
	filename := downloader.BuildFilename(downloader.FilenameConfig{
		Ext: filepath.Ext(action.Quality.URL),
	})
	if filename == "" {
		filename = "media" + downloader.ExtOrDefault(action.Quality.URL, "mp4")
	}
	artifact, err := d.downloader.DownloadAndWait(ctx, principal, downloader.DownloadRequest{
		URL:      action.Quality.URL,
		Filename: filename,
	})
	if err != nil {
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyDownloadFailed))
		return nil
	}
	info, err := os.Lstat(artifact.Path)
	if err != nil || !info.Mode().IsRegular() {
		cleanupArtifact(artifact.Path)
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyDownloadFailed))
		return nil
	}
	if err := d.messenger.SendDocument(ctx, actor.ChatID, DocumentUpload{
		Filename:    downloader.SafeFilename(filepath.Base(artifact.Path)),
		ContentType: downloader.MIMEFromExt(filepath.Ext(artifact.Path), "application/octet-stream"),
		SizeBytes:   info.Size(),
		Path:        artifact.Path,
	}); err != nil {
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copySendFileFailed))
	}
	cleanupArtifact(artifact.Path)
	return nil
}

func (d *CommandDispatcher) resolveActorLocale(ctx context.Context, actor Actor) Actor {
	locale, err := d.accounts.ResolveLocale(ctx, actor)
	if err == nil {
		actor.Locale = locale
	}
	return actor
}

func (d *CommandDispatcher) setLocale(ctx context.Context, callbackID string, actor Actor, locale Locale) error {
	if err := d.accounts.SetLocale(ctx, actor, locale); err != nil {
		return d.messenger.AnswerCallback(ctx, callbackID, localized(actor.Locale, copyStatusUnavailable))
	}
	actor.Locale = locale
	if commandSetter, ok := d.messenger.(interface {
		SetChatCommands(context.Context, int64, []BotCommand) error
	}); ok {
		_ = commandSetter.SetChatCommands(ctx, actor.ChatID, commandsForLocale(locale))
	}
	_ = d.messenger.AnswerCallback(ctx, callbackID, "")
	if locale == LocaleIndonesian {
		return d.messenger.SendMessage(ctx, actor.ChatID, "✅ Bahasa diubah ke Bahasa Indonesia.")
	}
	return d.messenger.SendMessage(ctx, actor.ChatID, "✅ Language changed to English.")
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
		{Text: "Bahasa Indonesia", CallbackData: menuLanguageIDCallback},
		{Text: "English", CallbackData: menuLanguageENCallback},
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
	if strings.TrimSpace(result.SourceURL) == "" {
		result.SourceURL = rawURL
	}

	_ = d.messenger.EditMessage(ctx, actor.ChatID, statusID, progressText(localized(actor.Locale, copyResolvingMedia), 5, 8))

	candidates := automaticQualityCandidates(result.Media)
	var deliveredItem *downloader.MediaItem
	for index, item := range candidates {
		if item.FileSize > telegramDocumentLimit {
			continue
		}
		tooLarge, delivered := d.downloadItem(ctx, actor, principal, result, item, statusID)
		if delivered {
			deliveredItem = &item
			break
		}
		if !tooLarge {
			return nil
		}
		if index == len(candidates)-1 {
			break
		}
	}
	if deliveredItem == nil {
		return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyFileTooLarge))
	}

	// Send alternative quality callback button
	for _, c := range candidates {
		if c.Quality != deliveredItem.Quality {
			altLabel := "SD"
			if isSDQuality(*deliveredItem) {
				altLabel = "HD"
			}
			token, err := d.callbacks.Issue(ctx, actor.TelegramUserID, CallbackAction{
				Quality: &QualityAction{
					URL:     c.URL,
					Quality: c.Quality,
				},
			})
			if err == nil {
				_ = d.messenger.SendQualityButtons(ctx, actor.ChatID,
					fmt.Sprintf("✅ %s", localized(actor.Locale, copyDownloadComplete)),
					[]CallbackButton{{
						Text:         altLabel,
						CallbackData: qualityCallbackPrefix + token,
					}},
					URLButton{Text: localized(actor.Locale, copyOriginURL), URL: result.SourceURL},
				)
			}
			break
		}
	}
	return nil
}

func (d *CommandDispatcher) downloadItem(ctx context.Context, actor Actor, principal downloader.Principal, result *downloader.Result, item downloader.MediaItem, statusID int64) (tooLarge, delivered bool) {
	quality := strings.TrimSpace(item.Quality)
	if quality == "" {
		quality = item.Ext
	}
	if quality == "" {
		quality = "media"
	}
	_ = d.messenger.EditMessage(ctx, actor.ChatID, statusID, localized(actor.Locale, copyDownloading))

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
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyDownloadFailed))
		return false, false
	}
	info, err := os.Lstat(artifact.Path)
	if err != nil || !info.Mode().IsRegular() {
		cleanupArtifact(artifact.Path)
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyDownloadFailed))
		return false, false
	}
	if info.Size() > telegramDocumentLimit {
		cleanupArtifact(artifact.Path)
		return true, false
	}
	upload := DocumentUpload{
		Filename:    downloader.SafeFilename(filepath.Base(artifact.Path)),
		ContentType: downloader.MIMEFromExt(filepath.Ext(artifact.Path), "application/octet-stream"),
		SizeBytes:   info.Size(),
		Path:        artifact.Path,
	}
	label := "𝗛𝗗"
	if isSDQuality(item) {
		label = "𝗦𝗗"
	}
	buttons := make([]URLButton, 0, 2)
	if strings.HasPrefix(result.SourceURL, "http://") || strings.HasPrefix(result.SourceURL, "https://") {
		buttons = append(buttons, URLButton{Text: label, URL: result.SourceURL}, URLButton{Text: localized(actor.Locale, copyOriginURL), URL: result.SourceURL})
	}
	author := html.EscapeString(truncateRunes(result.Author, 180))
	title := html.EscapeString(truncateRunes(result.Title, 780))
	caption := fmt.Sprintf("<b>%s</b>\n%s", author, title)
	err = d.messenger.SendMedia(ctx, actor.ChatID, MediaUpload{DocumentUpload: upload, Caption: caption, Video: strings.HasPrefix(upload.ContentType, "video/"), Buttons: buttons})
	cleanupArtifact(artifact.Path)
	if err != nil {
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copySendFileFailed))
		return false, false
	}
	_ = d.messenger.DeleteMessage(ctx, actor.ChatID, statusID)
	return false, true
}

func automaticQualityCandidates(media []downloader.MediaItem) []downloader.MediaItem {
	items := append([]downloader.MediaItem(nil), media...)
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Height != items[j].Height {
			return items[i].Height > items[j].Height
		}
		if items[i].Width != items[j].Width {
			return items[i].Width > items[j].Width
		}
		if items[i].FileSize != items[j].FileSize {
			return items[i].FileSize > items[j].FileSize
		}
		return items[i].Quality > items[j].Quality
	})
	if len(items) < 2 {
		return items
	}
	best := items[0]
	for _, item := range items[1:] {
		if isSDQuality(item) {
			return []downloader.MediaItem{best, item}
		}
	}
	return []downloader.MediaItem{best}
}

func isSDQuality(item downloader.MediaItem) bool {
	quality := strings.ToLower(item.Quality)
	return (item.Height > 0 && item.Height <= 576) || strings.Contains(quality, "sd") || strings.Contains(quality, "480") || strings.Contains(quality, "360")
}

func truncateRunes(value string, limit int) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit-1]) + "…"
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
