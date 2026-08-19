package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"fetchmoona/internal/downloader"
	"fetchmoona/internal/downloader/engine"
)

const (
	fallbackCallbackPrefix = "fallback:"
	qualityCallbackPrefix  = "quality:"
	mp3CallbackPrefix      = "mp3:"
	menuHelpCallback       = "menu_help"
	menuStatusCallback     = "menu_status"
	menuLanguageIDCallback = "menu_language_id"
	menuLanguageENCallback = "menu_language_en"
)

var urlRegex = regexp.MustCompile(`https?://[^\s<>"']+`)

// linkCodeRegex matches Console-issued one-time codes: DA-XXXXXXXX-XXXXXXXX-XXXXXXXX-XXXXXXXX
var linkCodeRegex = regexp.MustCompile(`(?i)^DA-[0-9A-F]{8}(?:-[0-9A-F]{8}){3}$`)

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
	actor = d.resolveActorPreferences(ctx, actor)
	command, argument := parseCommand(message.Text)
	switch command {
	case "/start":
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyStart))
	case "/help":
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyHelp))
	case "/status":
		return d.status(ctx, actor)
	case "/admin":
		return d.adminStatus(ctx, actor)
	case "/link":
		return d.linkAccount(ctx, actor, argument)
	case "/unlink":
		return d.unlinkAccount(ctx, actor)
	case "/showdesc":
		return d.toggleHideQuote(ctx, actor)
	case "/sd":
		actor.MessageID = message.MessageID
		return d.download(ctx, actor, argument, true)
	default:
		// Bare paste from Console: accept code without requiring /link prefix.
		if code := extractLinkCode(message.Text); code != "" {
			return d.linkAccount(ctx, actor, code)
		}
		if url := firstURL(message.Text); url != "" {
			actor.MessageID = message.MessageID
			return d.download(ctx, actor, url, false)
		}
		return d.sendDefaultMenu(ctx, actor)
	}
}

func (d *CommandDispatcher) dispatchCallback(ctx context.Context, callback CallbackQuery) error {
	if callback.Message == nil {
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(localeFor(callback.From.LanguageCode), copyCallbackInvalid))
	}
	actor := actorFrom(callback.Message.Chat.ID, callback.From)
	actor = d.resolveActorPreferences(ctx, actor)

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
	case strings.HasPrefix(callback.Data, mp3CallbackPrefix):
		prefix = mp3CallbackPrefix
	default:
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyCallbackInvalid))
	}

	action, err := d.callbacks.Consume(ctx, actor.TelegramUserID, strings.TrimPrefix(callback.Data, prefix))
	if errors.Is(err, ErrCallbackReplay) {
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyProcessing))
	}
	if err != nil {
		if !errors.Is(err, ErrCallbackExpired) && !errors.Is(err, ErrCallbackOwner) {
			slog.Error("telegram callback consume failed", "action", prefix, "chat_id", actor.ChatID, "error", err)
		}
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyCallbackExpired))
	}
	if action.Fallback != nil {
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyFallbackReady))
	}
	if action.Quality == nil && action.Mp3 == nil {
		return d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyCallbackInvalid))
	}

	_ = d.messenger.AnswerCallback(ctx, callback.ID, localized(actor.Locale, copyProcessing))
	if action.Mp3 != nil {
		d.startMP3Conversion(actor, action.Mp3.URL)
		return nil
	}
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
			tooLarge, _ := d.downloadItem(ctx, actor, principal, result, item, statusID)
			if tooLarge {
				_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyFileTooLarge))
			}
			return nil
		}
	}
	_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyNoFormats))
	return nil
}

func (d *CommandDispatcher) resolveActorPreferences(ctx context.Context, actor Actor) Actor {
	locale, err := d.accounts.ResolveLocale(ctx, actor)
	if err == nil {
		actor.Locale = locale
	}
	hideQuote, err := d.accounts.ResolveHideQuote(ctx, actor)
	if err == nil {
		actor.HideQuote = hideQuote
	}
	return actor
}

func (d *CommandDispatcher) toggleHideQuote(ctx context.Context, actor Actor) error {
	// Captions are hidden by default. /showdesc opts the user into descriptions.
	hide := !actor.HideQuote
	if err := d.accounts.SetHideQuote(ctx, actor, hide); err != nil {
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyStatusUnavailable))
	}
	if hide {
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyHideQuoteEnabled))
	}
	return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyHideQuoteDisabled))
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

func (d *CommandDispatcher) adminStatus(ctx context.Context, actor Actor) error {
	account, _, err := d.accounts.Status(ctx, actor)
	if err != nil || !account.Admin {
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyUnknown))
	}
	if actor.Locale == LocaleIndonesian {
		return d.messenger.SendMessage(ctx, actor.ChatID, "🛡️ Mode Admin Aktif\n\nTelegram ID kamu diizinkan oleh konfigurasi server. Download Telegram tidak mengonsumsi kuota.")
	}
	return d.messenger.SendMessage(ctx, actor.ChatID, "🛡️ Admin Mode Active\n\nYour Telegram ID is allowed by server configuration. Telegram downloads do not consume quota.")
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

// download sends the best automatic format for a direct URL, or the lowest
// available format when lowQuality is requested through /sd.
func (d *CommandDispatcher) download(ctx context.Context, actor Actor, rawURL string, lowQuality bool) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return d.messenger.SendMessage(ctx, actor.ChatID, localized(actor.Locale, copyLinkUsage))
	}

	statusID, sendErr := d.messenger.SendMessageID(ctx, actor.ChatID, localized(actor.Locale, copyExtracting))
	if sendErr != nil {
		slog.Error("telegram: send initial message failed", "chat_id", actor.ChatID, "user_id", actor.TelegramUserID, "error", sendErr)
		return sendErr
	}
	_ = d.messenger.EditMessage(ctx, actor.ChatID, statusID, progressText(localized(actor.Locale, copyExtractingSource), 2, 8))

	account, quota, err := d.accounts.Status(ctx, actor)
	if err != nil {
		return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyServerBusy))
	}
	if quota.Remaining == 0 {
		return d.editOrSend(ctx, actor, statusID, quotaExceededMessage(actor.Locale, quota.ResetAt))
	}

	principal := downloaderPrincipal(account, actor)
	result, err := d.downloader.Extract(ctx, principal, downloader.ExtractRequest{URL: rawURL})
	if err != nil {
		return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyExtractFailed))
	}
	if result == nil || len(result.Media) == 0 {
		return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyNoFormats))
	}
	account, quota, err = d.accounts.ReserveLink(ctx, actor)
	if errors.Is(err, ErrQuotaExceeded) {
		return d.editOrSend(ctx, actor, statusID, quotaExceededMessage(actor.Locale, quota.ResetAt))
	}
	if err != nil {
		return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyServerBusy))
	}
	principal = downloaderPrincipal(account, actor)
	if strings.TrimSpace(result.SourceURL) == "" {
		result.SourceURL = rawURL
	}

	_ = d.messenger.EditMessage(ctx, actor.ChatID, statusID, progressText(localized(actor.Locale, copyResolvingMedia), 5, 8))

	if isGalleryResult(result) {
		if err := d.downloadGallery(ctx, actor, principal, result, statusID); err != nil {
			return err
		}
		_ = d.messenger.DeleteMessage(ctx, actor.ChatID, statusID)
		_ = d.messenger.DeleteMessage(ctx, actor.ChatID, actor.MessageID)
		return nil
	}

	candidates := automaticQualityCandidates(result.Media)
	if lowQuality {
		candidates = automaticSDQualityCandidates(result.Media)
	}
	var deliveredItem *downloader.MediaItem
	for index, item := range candidates {
		if item.FileSize > telegramDocLimit {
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
	// Delete the user's original URL message
	_ = d.messenger.DeleteMessage(ctx, actor.ChatID, actor.MessageID)
	return nil
}

func isGalleryResult(result *downloader.Result) bool {
	if result == nil || len(result.Media) < 2 {
		return false
	}
	for _, item := range result.Media {
		if downloader.IdentifyMediaExtension(item.Ext).Category != downloader.Image {
			return false
		}
	}
	// Some native providers label multi-image posts as "post" instead of
	// "carousel", so the complete media set is authoritative.
	return true
}

func (d *CommandDispatcher) downloadGallery(ctx context.Context, actor Actor, principal downloader.Principal, result *downloader.Result, statusID int64) error {
	for start := 0; start < len(result.Media); start += telegramAlbumItemLimit {
		end := start + telegramAlbumItemLimit
		if end > len(result.Media) {
			end = len(result.Media)
		}
		if err := d.downloadGalleryBatch(ctx, actor, principal, result, result.Media[start:end], statusID); err != nil {
			return err
		}
	}
	return nil
}

func (d *CommandDispatcher) downloadGalleryBatch(ctx context.Context, actor Actor, principal downloader.Principal, result *downloader.Result, items []downloader.MediaItem, statusID int64) error {
	uploads := make([]MediaAlbumItem, len(items))
	paths := make([]string, len(items))
	var mu sync.Mutex
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		for _, path := range paths {
			if path != "" {
				cleanupArtifact(path)
			}
		}
	}()

	sem := make(chan struct{}, 3) // Bound concurrent gallery downloads
	errCh := make(chan error, len(items))

	for idx, item := range items {
		sem <- struct{}{}
		go func(i int, itm downloader.MediaItem) {
			defer func() { <-sem }()
			filename := itm.Filename
			if filename == "" {
				filename = downloader.BuildFilename(downloader.FilenameConfig{Author: result.Author, Title: result.Title, PostID: result.PostID, Platform: result.Platform, Ext: itm.Ext})
			}
			artifact, err := d.downloader.DownloadAndWait(ctx, principal, downloader.DownloadRequest{URL: itm.URL, AudioURL: itm.AudioURL, SourceURL: result.SourceURL, Filename: filename, Author: result.Author, Title: result.Title, Platform: result.Platform, PostID: result.PostID, Ext: itm.Ext})
			if err != nil {
				d.invalidateExpiredExtractCache(result, err)
				errCh <- fmt.Errorf("download failed: %w", err)
				return
			}
			mu.Lock()
			paths[i] = artifact.Path
			mu.Unlock()
			info, err := os.Lstat(artifact.Path)
			if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > telegramDocLimit {
				errCh <- fmt.Errorf("file too large or invalid")
				return
			}
			identity, err := downloader.IdentifyMediaFile(artifact.Path, itm.Ext)
			if err != nil || identity.Category != downloader.Image {
				d.logMediaIdentificationFailure("gallery", result, itm, artifact.Path, identity, err)
				errCh <- fmt.Errorf("invalid format")
				return
			}
			uploads[i] = MediaAlbumItem{DocumentUpload: DocumentUpload{Filename: downloader.SafeFilename(filepath.Base(artifact.Path)), ContentType: identity.MIME, SizeBytes: info.Size(), Path: artifact.Path}, Kind: MediaKindPhoto}
			errCh <- nil
		}(idx, item)
	}

	for range items {
		if err := <-errCh; err != nil {
			return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyDownloadFailed))
		}
	}

	if len(uploads) == 1 {
		upload := MediaUpload{DocumentUpload: uploads[0].DocumentUpload, Caption: buildMediaCaption(result, actor.HideQuote), Kind: uploads[0].Kind}
		if err := d.messenger.SendMedia(ctx, actor.ChatID, upload); err != nil {
			d.logMediaDeliveryFailure("gallery_single", result, items[0], upload.DocumentUpload, upload.Kind, err)
			return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copySendFileFailed))
		}
		return nil
	}
	_ = d.messenger.SendChatAction(ctx, actor.ChatID, galleryUploadAction(uploads))
	if err := d.messenger.SendMediaAlbum(ctx, actor.ChatID, MediaAlbumUpload{Items: uploads, Caption: buildMediaCaption(result, actor.HideQuote)}); err != nil {
		slog.Warn("telegram media delivery failed", "mode", "gallery", "platform", result.Platform, "media_count", len(uploads), "error", err)
		return d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copySendFileFailed))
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
	// Detach from the webhook request context: Railway/Telegram may cancel
	// the request context after the HTTP response is written, but the engine
	// download goroutine survives via context.WithoutCancel. Use a bounded
	// background context so WaitForTask can observe the terminal state.
	dlCtx, dlCancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer dlCancel()
	artifact, err := d.downloader.DownloadAndWait(dlCtx, principal, downloader.DownloadRequest{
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
		d.invalidateExpiredExtractCache(result, err)
		slog.Error("telegram download failed", "platform", result.Platform, "url", item.URL, "ext", item.Ext, "error", err)
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyDownloadFailed))
		return false, false
	}
	info, err := os.Lstat(artifact.Path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		slog.Error("telegram artifact invalid", "platform", result.Platform, "path", artifact.Path, "lstat_error", err, "task_status", artifact.Task.Status, "task_error", artifact.Task.Error)
		cleanupArtifact(artifact.Path)
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyDownloadFailed))
		return false, false
	}
	if info.Size() > telegramDocLimit {
		cleanupArtifact(artifact.Path)
		return true, false
	}
	identity, err := downloader.IdentifyMediaFile(artifact.Path, item.Ext)
	if err != nil || identity.Category == downloader.Unknown {
		d.logMediaIdentificationFailure("single", result, item, artifact.Path, identity, err)
		cleanupArtifact(artifact.Path)
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyNoFormats))
		return false, false
	}
	upload := DocumentUpload{
		Filename:    downloader.SafeFilename(filepath.Base(artifact.Path)),
		ContentType: identity.MIME,
		SizeBytes:   info.Size(),
		Path:        artifact.Path,
	}
	caption := buildMediaCaption(result, actor.HideQuote)

	// Show sending status and presence before uploading to Telegram.
	_ = d.messenger.EditMessage(ctx, actor.ChatID, statusID, localized(actor.Locale, copyDownloading))
	kind := mediaKindForCategory(identity.Category)
	_ = d.messenger.SendChatAction(ctx, actor.ChatID, uploadActionForMediaKind(kind))

	// Build inline keyboard:
	//   Row 1: [🎧 Convert to MP3]            (callback)
	//   Row 2: [SD/HD] [Origin URL]            (URL pair, side by side)
	keyboard := d.mediaKeyboard(ctx, actor, result, item)
	err = d.messenger.SendMedia(ctx, actor.ChatID, MediaUpload{
		DocumentUpload: upload,
		Caption:        caption,
		Kind:           kind,
		KeyboardRows:   keyboard,
	})
	cleanupArtifact(artifact.Path)
	if err != nil {
		d.logMediaDeliveryFailure("single", result, item, upload, kind, err)
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copySendFileFailed))
		return false, false
	}
	_ = d.messenger.DeleteMessage(ctx, actor.ChatID, statusID)
	return false, true
}

const telegramCaptionTextLimit = 900

// buildMediaCaption returns the caption shown under delivered extraction
// results. Author/profile text is intentionally dropped; the description is
// a Telegram blockquote and complete **bold** pairs render as bold HTML.
func buildMediaCaption(result *downloader.Result, hideQuote bool) string {
	if result == nil || hideQuote {
		return ""
	}
	return formatTelegramMessage(truncateTelegramCaptionText(strings.TrimSpace(result.Title)))
}

func truncateTelegramCaptionText(text string) string {
	units := 0
	for index, r := range text {
		runeUnits := 1
		if r > 0xFFFF {
			runeUnits = 2
		}
		if units+runeUnits > telegramCaptionTextLimit {
			return strings.TrimSpace(text[:index])
		}
		units += runeUnits
	}
	return text
}

// mediaKeyboard returns the rows for the inline keyboard attached to a
// delivered media message. The first row holds the MP3 callback when the
// delivered media is video; the second row pairs the alternative-quality URL
// with the Origin URL.
func (d *CommandDispatcher) mediaKeyboard(ctx context.Context, actor Actor, result *downloader.Result, item downloader.MediaItem) [][]InlineButton {
	rows := make([][]InlineButton, 0, 2)
	originURL := originPageURL(result)

	// Row 1: MP3 conversion is meaningful for video media, even when providers
	// label the extract as "post"/"reel" instead of "video".
	if supportsMP3Conversion(result, item) {
		if token, err := d.callbacks.Issue(ctx, actor.TelegramUserID, CallbackAction{Mp3: &Mp3Action{URL: originURL}}); err == nil && token != "" {
			rows = append(rows, []InlineButton{
				{Text: localized(actor.Locale, copyMenuConvert), CallbackData: mp3CallbackPrefix + token},
			})
		}
	}

	// Row 2: alternative-quality URL + Origin URL, side by side
	if strings.HasPrefix(originURL, "http://") || strings.HasPrefix(originURL, "https://") {
		altLabel, altURL := d.alternativeQualityButton(result, item)
		row := []InlineButton{
			{Text: altLabel, URL: altURL},
			{Text: localized(actor.Locale, copyOriginURL), URL: originURL},
		}
		rows = append(rows, row)
	}
	return rows
}

// supportsMP3Conversion reports whether the delivered media can yield audio.
// Prefer the concrete media item over provider ContentType, which is often
// "post" for Facebook reels/videos.
func supportsMP3Conversion(result *downloader.Result, item downloader.MediaItem) bool {
	if downloader.IdentifyMediaExtension(item.Ext).Category == downloader.Video {
		return true
	}
	if downloader.IsVideoFormat(downloader.ExtFromURL(item.URL)) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(result.ContentType)) {
	case "video", "reel":
		return true
	default:
		return false
	}
}

// originPageURL returns the clean page URL shown on Origin buttons and stored
// in MP3 callbacks. Tracking/share nesting must not appear in chat UI.
func originPageURL(result *downloader.Result) string {
	if result == nil {
		return ""
	}
	return downloader.CleanOriginURL(result.SourceURL)
}

func (d *CommandDispatcher) alternativeQualityButton(result *downloader.Result, item downloader.MediaItem) (string, string) {
	altLabel := "𝗦𝗗"
	if isSDQuality(item) {
		altLabel = "𝗛𝗗"
	}
	for _, alt := range result.Media {
		if alt.Quality != item.Quality && alt.URL != "" && alt.FileSize <= telegramDocLimit {
			return altLabel, alt.URL
		}
	}
	return altLabel, result.SourceURL
}

// waitForTask polls the downloader service until the task finishes.
const mp3CallbackTimeout = 10 * time.Minute

// startMP3Conversion acknowledges the inline callback before starting work.
// Telegram retries webhook requests that take too long; keeping conversion off
// the request path prevents a retry from consuming the one-time MP3 token.
func (d *CommandDispatcher) startMP3Conversion(actor Actor, sourceURL string) {
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Error("telegram MP3 conversion worker panicked", "chat_id", actor.ChatID, "panic", recovered)
			}
		}()

		ctx, cancel := context.WithTimeout(context.Background(), mp3CallbackTimeout)
		defer cancel()
		statusID, _ := d.messenger.SendMessageID(ctx, actor.ChatID, localized(actor.Locale, copyConverting))
		if tooLarge, _ := d.convertAndSendMp3(ctx, actor, sourceURL, statusID); tooLarge {
			_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyFileTooLarge))
		}
	}()
}

func waitForTask(ctx context.Context, s *downloader.Service, taskID string) (downloader.Artifact, error) {
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		task, found := s.Status(taskID)
		if !found {
			return downloader.Artifact{}, fmt.Errorf("downloader: task disappeared")
		}
		switch task.Status {
		case engine.StatusCompleted:
			if task.OutputPath == "" {
				return downloader.Artifact{}, fmt.Errorf("downloader: completed task has no output")
			}
			return downloader.Artifact{Task: task, Path: s.ResolvePath(task.OutputPath)}, nil
		case engine.StatusFailed, engine.StatusCancelled:
			return downloader.Artifact{}, fmt.Errorf("downloader: task %s: %s", task.Status, task.Error)
		}
		select {
		case <-ctx.Done():
			return downloader.Artifact{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

// convertAndSendMp3 fetches the original post, picks the best media item,
// and converts it to MP3 via the downloader Convert service.
func (d *CommandDispatcher) convertAndSendMp3(ctx context.Context, actor Actor, sourceURL string, statusID int64) (tooLarge, delivered bool) {
	if statusID > 0 {
		_ = d.messenger.EditMessage(ctx, actor.ChatID, statusID, localized(actor.Locale, copyConverting))
	}
	account, _, err := d.accounts.Status(ctx, actor)
	if err != nil {
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyDownloadFailed))
		return false, false
	}
	principal := downloaderPrincipal(account, actor)
	result, err := d.downloader.Extract(ctx, principal, downloader.ExtractRequest{URL: sourceURL})
	if err != nil || result == nil || len(result.Media) == 0 {
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyExtractFailed))
		return false, false
	}
	candidates := automaticQualityCandidates(result.Media)
	if len(candidates) == 0 {
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyNoAudio))
		return false, false
	}
	item := candidates[0]
	filename := downloader.BuildFilename(downloader.FilenameConfig{
		Author:   result.Author,
		Title:    result.Title,
		PostID:   result.PostID,
		Platform: result.Platform,
		Ext:      "mp3",
	})
	task, err := d.downloader.Convert(ctx, principal, downloader.ConvertRequest{
		URL:       mp3SourceURL(item),
		SourceURL: result.SourceURL,
		Format:    "mp3",
		AudioOnly: true,
		Filename:  filename,
	})
	if err != nil {
		d.logConversionFailure("start", result, item, err)
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyConvertFailed))
		return false, false
	}
	artifact, err := waitForTask(ctx, d.downloader, task.TaskID)
	if err != nil {
		d.invalidateExpiredExtractCache(result, err)
		d.logConversionFailure("task", result, item, err)
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyConvertFailed))
		return false, false
	}
	info, err := os.Lstat(artifact.Path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		cleanupArtifact(artifact.Path)
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copyConvertFailed))
		return false, false
	}
	if info.Size() > telegramDocLimit {
		cleanupArtifact(artifact.Path)
		return true, false
	}
	_ = d.messenger.SendChatAction(ctx, actor.ChatID, ChatActionUploadVoice)
	upload := DocumentUpload{
		Filename:    downloader.SafeFilename(filepath.Base(artifact.Path)),
		ContentType: "audio/mpeg",
		SizeBytes:   info.Size(),
		Path:        artifact.Path,
	}
	caption := buildMediaCaption(result, actor.HideQuote)
	if err := d.messenger.SendMedia(ctx, actor.ChatID, MediaUpload{
		DocumentUpload: upload,
		Caption:        caption,
		Kind:           MediaKindAudio,
		Buttons: []URLButton{
			{Text: localized(actor.Locale, copyOriginURL), URL: originPageURL(result)},
		},
	}); err != nil {
		cleanupArtifact(artifact.Path)
		d.logMediaDeliveryFailure("mp3", result, item, upload, MediaKindAudio, err)
		_ = d.editOrSend(ctx, actor, statusID, localized(actor.Locale, copySendFileFailed))
		return false, false
	}
	cleanupArtifact(artifact.Path)
	_ = d.messenger.DeleteMessage(ctx, actor.ChatID, statusID)
	return false, true
}

// mp3SourceURL prefers the extractor's dedicated audio stream. Split video
// formats carry a video-only URL plus AudioURL; converting the video URL would
// make ffmpeg fail because it has no audio stream.
func mp3SourceURL(item downloader.MediaItem) string {
	if audioURL := strings.TrimSpace(item.AudioURL); audioURL != "" {
		return audioURL
	}
	return item.URL
}

func mediaKindForCategory(category downloader.Category) MediaKind {
	switch category {
	case downloader.Image:
		return MediaKindPhoto
	case downloader.Audio:
		return MediaKindAudio
	default:
		return MediaKindVideo
	}
}

func (d *CommandDispatcher) logMediaIdentificationFailure(mode string, result *downloader.Result, item downloader.MediaItem, path string, identity downloader.MediaIdentity, err error) {
	_ = path // Local paths must never be emitted in application logs.
	platform := ""
	if result != nil {
		platform = result.Platform
	}
	slog.Warn("telegram media identification failed", "mode", mode, "platform", platform, "declared_ext", item.Ext, "identified_mime", identity.MIME, "identified_category", identity.Category.String(), "error", err)
}

func (d *CommandDispatcher) logMediaDeliveryFailure(mode string, result *downloader.Result, item downloader.MediaItem, upload DocumentUpload, kind MediaKind, err error) {
	platform := ""
	if result != nil {
		platform = result.Platform
	}
	slog.Warn("telegram media delivery failed", "mode", mode, "platform", platform, "declared_ext", item.Ext, "identified_mime", upload.ContentType, "media_kind", kind, "size_bytes", upload.SizeBytes, "error_class", mediaErrorClass(err), "error", err)
}

func (d *CommandDispatcher) logConversionFailure(stage string, result *downloader.Result, item downloader.MediaItem, err error) {
	platform := ""
	if result != nil {
		platform = result.Platform
	}
	slog.Warn("telegram mp3 conversion failed", "stage", stage, "platform", platform, "declared_ext", item.Ext, "has_audio_url", strings.TrimSpace(item.AudioURL) != "", "error_class", mediaErrorClass(err), "error", err)
}

func (d *CommandDispatcher) invalidateExpiredExtractCache(result *downloader.Result, err error) {
	if result == nil || !result.CacheHit || !isExpiredMediaError(err) {
		return
	}
	d.downloader.InvalidateExtractCache(downloader.ExtractRequest{URL: result.SourceURL})
	slog.Info("telegram extract cache invalidated", "platform", result.Platform, "reason", mediaErrorClass(err))
}

func isExpiredMediaError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	for _, token := range []string{"403", "401", "410", "expired", "forbidden", "access denied", "signature", "token"} {
		if strings.Contains(message, token) {
			return true
		}
	}
	return false
}

func mediaErrorClass(err error) string {
	if err == nil {
		return ""
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "ffmpeg"):
		return "ffmpeg_failure"
	case isExpiredMediaError(err):
		return "upstream_expired"
	case strings.Contains(message, "timeout"):
		return "timeout"
	case strings.Contains(message, "invalid or blocked url"), strings.Contains(message, "ssrf"):
		return "ssrf_blocked"
	default:
		return "media_failure"
	}
}

func uploadActionForMediaKind(kind MediaKind) string {
	switch kind {
	case MediaKindVideo:
		return ChatActionUploadVideo
	case MediaKindPhoto:
		return ChatActionUploadPhoto
	case MediaKindAudio:
		return ChatActionUploadVoice
	default:
		return ChatActionTyping
	}
}

func galleryUploadAction(items []MediaAlbumItem) string {
	for _, item := range items {
		if item.Kind == MediaKindVideo {
			return ChatActionUploadVideo
		}
	}
	return ChatActionUploadPhoto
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

// automaticSDQualityCandidates returns the lowest explicit SD format first.
// When a provider omits an SD label, it falls back to the lowest resolution
// rather than silently sending the high-quality default.
func automaticSDQualityCandidates(media []downloader.MediaItem) []downloader.MediaItem {
	items := append([]downloader.MediaItem(nil), media...)
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Height != items[j].Height {
			return items[i].Height < items[j].Height
		}
		if items[i].Width != items[j].Width {
			return items[i].Width < items[j].Width
		}
		if items[i].FileSize != items[j].FileSize {
			return items[i].FileSize < items[j].FileSize
		}
		return items[i].Quality < items[j].Quality
	})
	for _, item := range items {
		if isSDQuality(item) {
			return []downloader.MediaItem{item}
		}
	}
	if len(items) == 0 {
		return nil
	}
	return []downloader.MediaItem{items[0]}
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
	// Captions stay hidden until a stored preference or /showdesc opts in.
	return Actor{
		TelegramUserID: user.ID,
		ChatID:         chatID,
		Username:       strings.TrimSpace(user.Username),
		Locale:         localeFor(user.LanguageCode),
		HideQuote:      true,
	}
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

func extractLinkCode(text string) string {
	code := strings.TrimSpace(text)
	if !linkCodeRegex.MatchString(code) {
		return ""
	}
	return strings.ToUpper(code)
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
