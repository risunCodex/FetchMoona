package telegram

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"fetchmoona/internal/accounts"

	"fetchmoona/internal/downloader"

	"github.com/google/uuid"
	"gopkg.in/telebot.v4"
)

const (
	EnvironmentDevelopment = "development"
	EnvironmentProduction  = "production"
	defaultMaxBodyBytes    = int64(1 << 20)
	telegramAPIBaseURL     = "https://api.telegram.org"
	telegramDocLimit       = int64(50 << 20)
	telegramPhotoLimit     = int64(10 << 20)
	telegramAlbumLimit     = 10
	telegramDispatchTimeout = 10 * time.Minute
	// DefaultTelegramUpdateLeaseTTL bounds the processing lease for one
	// admitted Telegram update. Re-exported so server composition can
	// pass a sensible default without importing accounts internals.
	DefaultTelegramUpdateLeaseTTL = 10 * time.Minute
)

// Config is the Telegram runtime configuration.
type Config struct {
	Environment     string
	BotToken        string
	WebhookURL      string
	WebhookSecret   string
	RedisURL        string
	AdminUserIDs    []int64
	MaxBodyBytes    int64
	ShutdownTimeout time.Duration
}

func (c Config) WithDefaults() Config {
	if c.MaxBodyBytes == 0 {
		c.MaxBodyBytes = defaultMaxBodyBytes
	}
	if c.ShutdownTimeout <= 0 {
		c.ShutdownTimeout = 15 * time.Second
	}
	return c
}

func (c Config) Validate() error {
	c = c.WithDefaults()
	if strings.TrimSpace(c.BotToken) == "" {
		return fmt.Errorf("telegram: TELEGRAM_BOT_TOKEN is required")
	}
	if c.MaxBodyBytes <= 0 || c.MaxBodyBytes > 4<<20 {
		return fmt.Errorf("telegram: TELEGRAM_MAX_BODY_BYTES must be between 1 and %d", 4<<20)
	}
	switch c.Environment {
	case EnvironmentDevelopment:
		if c.WebhookURL != "" || c.WebhookSecret != "" {
			return fmt.Errorf("telegram: webhooks are forbidden in development; polling is the only development mode")
		}
		return nil
	case EnvironmentProduction:
		if strings.TrimSpace(c.RedisURL) == "" {
			return fmt.Errorf("telegram: TELEGRAM_REDIS_URL is required in production")
		}
		if len(c.WebhookSecret) < 32 || len(c.WebhookSecret) > 256 || !isTelegramSecretToken(c.WebhookSecret) {
			return fmt.Errorf("telegram: TELEGRAM_WEBHOOK_SECRET must be 32 to 256 URL-safe bytes in production")
		}
		u, err := url.Parse(c.WebhookURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
			return fmt.Errorf("telegram: TELEGRAM_WEBHOOK_URL must be an absolute HTTPS URL without credentials or fragment")
		}
		return nil
	default:
		return fmt.Errorf("telegram: APP_ENV must explicitly be %q or %q", EnvironmentDevelopment, EnvironmentProduction)
	}
}

func isTelegramSecretToken(value string) bool {
	for i := range len(value) {
		c := value[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func (c Config) IsDevelopment() bool { return c.Environment == EnvironmentDevelopment }

// BotCommand is one command-menu entry registered with Telegram.
type BotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// TelegramAPI is the narrow contract used by the runtime.
type TelegramAPI interface {
	Messenger
	SetWebhook(ctx context.Context, webhookURL, secret string) error
	DeleteWebhook(ctx context.Context) error
	SetCommands(ctx context.Context, languageCode string, commands []BotCommand) error
	SetUserCommands(ctx context.Context, userID int64, languageCode string, commands []BotCommand) error
	GetUpdates(ctx context.Context, offset int64, timeoutSeconds int) ([]Update, error)
}

// Client wraps *telebot.Bot to expose the Messenger contract.
type Client struct {
	bot *telebot.Bot
}

func NewClient(token string, httpClient *http.Client) (*Client, error) {
	if strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("telegram: bot token is required")
	}
	settings := telebot.Settings{
		Token:   token,
		URL:     telegramAPIBaseURL,
		Poller:  nil, // dispatcher drives polling/webhook manually
		Updates: 100,
		OnError: func(err error, _ telebot.Context) { _ = err },
	}
	if httpClient != nil {
		settings.Client = httpClient
	}
	bot, err := telebot.NewBot(settings)
	if err != nil {
		return nil, fmt.Errorf("telegram: create telebot instance: %w", err)
	}
	return &Client{bot: bot}, nil
}

// Bot returns the underlying telebot.Bot.
func (c *Client) Bot() *telebot.Bot { return c.bot }

func (c *Client) chat(chatID int64) telebot.Recipient { return telebot.ChatID(chatID) }

// SendMessage posts a plain text message.
func (c *Client) SendMessage(ctx context.Context, chatID int64, text string) error {
	_, err := c.bot.Send(c.chat(chatID), text)
	return err
}

// SendMessageID posts a text message and returns its assigned ID.
func (c *Client) SendMessageID(ctx context.Context, chatID int64, text string) (int64, error) {
	msg, err := c.bot.Send(c.chat(chatID), text)
	if err != nil {
		return 0, err
	}
	return int64(msg.ID), nil
}

// EditMessage updates an existing message in place.
func (c *Client) EditMessage(ctx context.Context, chatID, messageID int64, text string) error {
	if messageID <= 0 {
		return nil
	}
	msg := &telebot.Message{ID: int(messageID), Chat: &telebot.Chat{ID: chatID}}
	_, err := c.bot.Edit(msg, text)
	return err
}

// DeleteMessage removes a message from the chat.
func (c *Client) DeleteMessage(ctx context.Context, chatID, messageID int64) error {
	if messageID <= 0 {
		return nil
	}
	return c.bot.Delete(&telebot.Message{ID: int(messageID), Chat: &telebot.Chat{ID: chatID}})
}

// SendChatAction posts a presence indicator.
func (c *Client) SendChatAction(ctx context.Context, chatID int64, action string) error {
	if chatID <= 0 {
		return nil
	}
	var ca telebot.ChatAction
	switch action {
	case ChatActionTyping:
		ca = telebot.Typing
	case ChatActionUploadPhoto:
		ca = telebot.UploadingPhoto
	case ChatActionUploadVideo:
		ca = telebot.UploadingVideo
	case ChatActionRecordVoice:
		ca = telebot.RecordingAudio
	case ChatActionUploadVoice:
		ca = telebot.UploadingAudio
	case ChatActionUploadDocument:
		ca = telebot.UploadingDocument
	case ChatActionChooseSticker:
		ca = telebot.ChoosingSticker
	case ChatActionFindLocation:
		ca = telebot.FindingLocation
	case ChatActionRecordVideo:
		ca = telebot.RecordingVideo
	default:
		return fmt.Errorf("telegram: unknown chat action %q", action)
	}
	return c.bot.Notify(c.chat(chatID), ca)
}

// SendMedia uploads an artifact using its intended Telegram media type. The
// inline keyboard is converted into telebot markup.
func (c *Client) SendMedia(ctx context.Context, chatID int64, upload MediaUpload) error {
	if upload.SizeBytes <= 0 || upload.SizeBytes > telegramDocLimit || strings.TrimSpace(upload.Path) == "" {
		return fmt.Errorf("telegram: invalid media upload")
	}
	info, err := os.Stat(upload.Path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != upload.SizeBytes {
		return fmt.Errorf("telegram: document artifact changed or is unsafe")
	}
	filename := upload.Filename
	if filename == "" {
		filename = filepathBase(upload.Path)
	}
	options := &telebot.SendOptions{
		ParseMode:   telebot.ModeHTML,
		ReplyMarkup: buildReplyMarkup(upload.KeyboardRows, upload.Buttons, upload.CallbackButtons),
	}
	switch upload.Kind {
	case MediaKindVideo:
		_, err = c.bot.Send(c.chat(chatID), &telebot.Video{File: telebot.FromDisk(upload.Path), Caption: upload.Caption, FileName: filename, MIME: upload.ContentType}, options)
	case MediaKindPhoto:
		_, err = c.bot.Send(c.chat(chatID), &telebot.Photo{File: telebot.FromDisk(upload.Path), Caption: upload.Caption}, options)
	case MediaKindAudio:
		_, err = c.bot.Send(c.chat(chatID), &telebot.Audio{File: telebot.FromDisk(upload.Path), Caption: upload.Caption, FileName: filename, MIME: upload.ContentType}, options)
	default:
		return fmt.Errorf("telegram: unsupported media kind %q", upload.Kind)
	}
	return err
}

// SendMediaAlbum uploads two through ten local photo/video artifacts as one
// Telegram media group. Telegram only permits the caption on the first item.
func (c *Client) SendMediaAlbum(ctx context.Context, chatID int64, upload MediaAlbumUpload) error {
	if len(upload.Items) < 2 || len(upload.Items) > telegramAlbumLimit {
		return fmt.Errorf("telegram: media album must contain 2 to %d items", telegramAlbumLimit)
	}
	album := make(telebot.Album, 0, len(upload.Items))
	for index, item := range upload.Items {
		if item.SizeBytes <= 0 || item.SizeBytes > telegramDocLimit || strings.TrimSpace(item.Path) == "" {
			return fmt.Errorf("telegram: invalid media album item %d", index)
		}
		info, err := os.Stat(item.Path)
		if err != nil || !info.Mode().IsRegular() || info.Size() != item.SizeBytes {
			return fmt.Errorf("telegram: media album artifact %d changed or is unsafe", index)
		}
		filename := item.Filename
		if filename == "" {
			filename = filepathBase(item.Path)
		}
		caption := ""
		if index == 0 {
			caption = upload.Caption
		}
		switch item.Kind {
		case MediaKindVideo:
			album = append(album, &telebot.Video{File: telebot.FromDisk(item.Path), Caption: caption, FileName: filename, MIME: item.ContentType})
		case MediaKindPhoto:
			if item.SizeBytes > telegramPhotoLimit {
				return fmt.Errorf("telegram: photo album item %d exceeds %d-byte limit", index, telegramPhotoLimit)
			}
			album = append(album, &telebot.Photo{File: telebot.FromDisk(item.Path), Caption: caption})
		default:
			return fmt.Errorf("telegram: album item %d has unsupported media kind %q", index, item.Kind)
		}
	}
	_, err := c.bot.SendAlbum(c.chat(chatID), album, telebot.ModeHTML)
	return err
}

// SendFallbackButton posts a one-row inline keyboard with one callback button.
func (c *Client) SendFallbackButton(ctx context.Context, chatID int64, text, callbackData string) error {
	if len(callbackData) > 64 {
		return fmt.Errorf("telegram: callback data exceeds Telegram's 64-byte limit")
	}
	options := &telebot.SendOptions{
		ReplyMarkup: &telebot.ReplyMarkup{
			InlineKeyboard: [][]telebot.InlineButton{{
				{Text: "Continue", Data: callbackData},
			}},
		},
	}
	_, err := c.bot.Send(c.chat(chatID), text, options)
	return err
}

// SendMenuButtons posts an inline keyboard with one row of callback buttons.
func (c *Client) SendMenuButtons(ctx context.Context, chatID int64, text string, buttons []CallbackButton) error {
	if len(buttons) == 0 {
		return c.SendMessage(ctx, chatID, text)
	}
	row := make([]telebot.InlineButton, 0, len(buttons))
	for _, button := range buttons {
		if strings.TrimSpace(button.Text) == "" || len(button.CallbackData) == 0 || len(button.CallbackData) > 64 {
			return fmt.Errorf("telegram: invalid menu callback button")
		}
		row = append(row, telebot.InlineButton{Text: button.Text, Data: button.CallbackData})
	}
	options := &telebot.SendOptions{
		ReplyMarkup: &telebot.ReplyMarkup{InlineKeyboard: [][]telebot.InlineButton{row}},
	}
	_, err := c.bot.Send(c.chat(chatID), text, options)
	return err
}

// SendQualityButtons posts a single-row keyboard mixing callback + URL buttons.
func (c *Client) SendQualityButtons(ctx context.Context, chatID int64, text string, buttons []CallbackButton, extras ...URLButton) error {
	if len(buttons) == 0 || len(buttons) > telegramAlbumLimit {
		return fmt.Errorf("telegram: quality button count must be 1 to %d", telegramAlbumLimit)
	}
	row := make([]telebot.InlineButton, 0, len(buttons)+len(extras))
	for _, button := range buttons {
		if strings.TrimSpace(button.Text) == "" || len(button.CallbackData) == 0 || len(button.CallbackData) > 64 {
			return fmt.Errorf("telegram: invalid quality callback button")
		}
		row = append(row, telebot.InlineButton{Text: button.Text, Data: button.CallbackData})
	}
	for _, extra := range extras {
		if strings.TrimSpace(extra.Text) == "" || strings.TrimSpace(extra.URL) == "" {
			continue
		}
		row = append(row, telebot.InlineButton{Text: extra.Text, URL: extra.URL})
	}
	options := &telebot.SendOptions{
		ReplyMarkup: &telebot.ReplyMarkup{InlineKeyboard: [][]telebot.InlineButton{row}},
	}
	_, err := c.bot.Send(c.chat(chatID), text, options)
	return err
}

// AnswerCallback acknowledges an inline button press.
func (c *Client) AnswerCallback(ctx context.Context, callbackID, text string) error {
	if len(text) > 200 {
		text = text[:200]
	}
	cb := &telebot.Callback{ID: callbackID}
	return c.bot.Respond(cb, &telebot.CallbackResponse{Text: text})
}

// SetWebhook registers the production webhook with a shared secret header.
func (c *Client) SetWebhook(ctx context.Context, webhookURL, secret string) error {
	_, err := c.bot.Raw("setWebhook", map[string]any{
		"url":          webhookURL,
		"secret_token": secret,
		"allowed_updates": []string{
			"message",
			"callback_query",
		},
		"drop_pending_updates": false,
	})
	return err
}

// DeleteWebhook removes the active webhook.
func (c *Client) DeleteWebhook(ctx context.Context) error {
	_, err := c.bot.Raw("deleteWebhook", map[string]any{"drop_pending_updates": false})
	return err
}

// SetCommands registers the bot's command menu for a given language code.
func (c *Client) SetCommands(ctx context.Context, languageCode string, commands []BotCommand) error {
	cmds := make([]telebot.Command, 0, len(commands))
	for _, cmd := range commands {
		cmds = append(cmds, telebot.Command{Text: cmd.Command, Description: cmd.Description})
	}
	if languageCode == "" {
		return c.bot.SetCommands(cmds)
	}
	return c.bot.SetCommands(cmds, languageCode)
}

// SetUserCommands pins a command menu to one private chat. The Bot API rejects
// chat_member scope for private chats, whose chat ID equals the user's ID.
func (c *Client) SetUserCommands(ctx context.Context, userID int64, languageCode string, commands []BotCommand) error {
	if userID <= 0 {
		return fmt.Errorf("telegram: command user ID must be positive")
	}
	cmds := make([]telebot.Command, 0, len(commands))
	for _, cmd := range commands {
		cmds = append(cmds, telebot.Command{Text: cmd.Command, Description: cmd.Description})
	}
	return c.bot.SetCommands(cmds, telebot.CommandScope{Type: telebot.CommandScopeChat, ChatID: userID}, languageCode)
}

// SetChatCommands pins a custom menu to a single chat.
func (c *Client) SetChatCommands(ctx context.Context, chatID int64, commands []BotCommand) error {
	cmds := make([]telebot.Command, 0, len(commands))
	for _, cmd := range commands {
		cmds = append(cmds, telebot.Command{Text: cmd.Command, Description: cmd.Description})
	}
	return c.bot.SetCommands(cmds, telebot.CommandScope{Type: telebot.CommandScopeChat, ChatID: chatID})
}

// GetUpdates long-polls Telegram for updates.
func (c *Client) GetUpdates(ctx context.Context, offset int64, timeoutSeconds int) ([]Update, error) {
	raw, err := c.bot.Raw("getUpdates", map[string]any{
		"offset":          offset,
		"timeout":         timeoutSeconds,
		"allowed_updates": []string{"message", "callback_query"},
	})
	if err != nil {
		return nil, err
	}
	var updates []Update
	if err := json.Unmarshal(raw, &updates); err != nil {
		return nil, fmt.Errorf("telegram: decode getUpdates: %w", err)
	}
	return updates, nil
}

// buildReplyMarkup converts our keyboard rows into the telebot reply markup.
func buildReplyMarkup(rows [][]InlineButton, fallbackURL []URLButton, fallbackCallback []CallbackButton) *telebot.ReplyMarkup {
	if len(rows) == 0 && len(fallbackURL) == 0 && len(fallbackCallback) == 0 {
		return nil
	}
	if len(rows) == 0 {
		all := make([]InlineButton, 0, len(fallbackURL)+len(fallbackCallback))
		for _, b := range fallbackURL {
			all = append(all, InlineButton{Text: b.Text, URL: b.URL})
		}
		for _, b := range fallbackCallback {
			all = append(all, InlineButton{Text: b.Text, CallbackData: b.CallbackData})
		}
		rows = make([][]InlineButton, 0, (len(all)+1)/2)
		for i := 0; i < len(all); i += 2 {
			end := i + 2
			if end > len(all) {
				end = len(all)
			}
			rows = append(rows, all[i:end])
		}
	}
	encoded := make([][]telebot.InlineButton, len(rows))
	for i, row := range rows {
		encoded[i] = make([]telebot.InlineButton, 0, len(row))
		for _, b := range row {
			switch {
			case b.URL != "":
				encoded[i] = append(encoded[i], telebot.InlineButton{Text: b.Text, URL: b.URL})
			case b.CallbackData != "":
				encoded[i] = append(encoded[i], telebot.InlineButton{Text: b.Text, Data: b.CallbackData})
			}
		}
	}
	return &telebot.ReplyMarkup{InlineKeyboard: encoded}
}

// Update / Message / CallbackQuery / Chat / User — kept as our own DTOs.
type Update struct {
	UpdateID      int64          `json:"update_id"`
	Message       *Message       `json:"message,omitempty"`
	CallbackQuery *CallbackQuery `json:"callback_query,omitempty"`
}

type Message struct {
	MessageID int64           `json:"message_id"`
	From      *User           `json:"from,omitempty"`
	Chat      Chat            `json:"chat"`
	Date      int64           `json:"date"`
	Text      string          `json:"text,omitempty"`
	Entities  []MessageEntity `json:"entities,omitempty"`
}

type MessageEntity struct {
	Type     string `json:"type"`
	Offset   int    `json:"offset"`
	Length   int    `json:"length"`
	URL      string `json:"url,omitempty"`
	Language string `json:"language,omitempty"`
}

type CallbackQuery struct {
	ID           string   `json:"id"`
	From         User     `json:"from"`
	Message      *Message `json:"message,omitempty"`
	Data         string   `json:"data,omitempty"`
	ChatInstance string   `json:"chat_instance,omitempty"`
}

type Chat struct {
	ID        int64  `json:"id"`
	Type      string `json:"type,omitempty"`
	Title     string `json:"title,omitempty"`
	Username  string `json:"username,omitempty"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
}

type User struct {
	ID           int64  `json:"id"`
	IsBot        bool   `json:"is_bot,omitempty"`
	FirstName    string `json:"first_name,omitempty"`
	LastName     string `json:"last_name,omitempty"`
	Username     string `json:"username,omitempty"`
	LanguageCode string `json:"language_code,omitempty"`
}

// Dispatcher receives an authenticated, validated Telegram update.
type Dispatcher interface {
	DispatchTelegramUpdate(ctx context.Context, update Update) error
}

// Poller continuously retrieves updates via long polling in development.
type Poller struct {
	api        TelegramAPI
	dispatcher Dispatcher
}

func NewPoller(api TelegramAPI, dispatcher Dispatcher) (*Poller, error) {
	if api == nil || dispatcher == nil {
		return nil, fmt.Errorf("telegram: poller requires API client and dispatcher")
	}
	return &Poller{api: api, dispatcher: dispatcher}, nil
}

func (p *Poller) Run(ctx context.Context) error {
	var offset int64
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		updates, err := p.api.GetUpdates(ctx, offset, 30)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(time.Second):
			}
			continue
		}
		for _, update := range updates {
			if update.UpdateID >= offset {
				offset = update.UpdateID + 1
			}
			if validateUpdate(update) == nil {
				_ = p.dispatcher.DispatchTelegramUpdate(ctx, update)
			}
		}
	}
}

func ParseRetryAfter(value string) (time.Duration, bool) {
	seconds, err := strconv.Atoi(value)
	if err != nil || seconds < 0 {
		return 0, false
	}
	return time.Duration(seconds) * time.Second, true
}

const telegramSecretHeader = "X-Telegram-Bot-Api-Secret-Token"

// WebhookHandler accepts Telegram webhook updates at a dedicated ingress.
type WebhookHandler struct {
	secretDigest [sha256.Size]byte
	maxBodyBytes int64
	dispatcher   Dispatcher
	reserver      UpdateReserver
	leaseTTL      time.Duration
	ownerInstance string
}

// UpdateReserver is the narrow dependency WebhookHandler needs to reserve
// Telegram updates durably. accounts.Store satisfies it through method
// promotion; tests inject an in-memory fake.
type UpdateReserver interface {
	ReserveTelegramUpdate(ctx context.Context, updateID int64, kind accounts.TelegramUpdateKind, ownerInstance string, leaseTTL time.Duration) (accounts.TelegramUpdateReserveOutcome, error)
}

// UpdateReservationFinalizer closes the durable processing lease after the
// dispatcher finishes. Without this, every accepted update remains in
// processing state until the ten-minute lease expires and Telegram retries
// are acknowledged as replays.
type UpdateReservationFinalizer interface {
	CompleteTelegramUpdate(ctx context.Context, operationID uuid.UUID, outcomeCode string) error
	FailTelegramUpdate(ctx context.Context, operationID uuid.UUID, outcomeCode string) error
}

// WebhookOption configures WebhookHandler construction.
type WebhookOption func(*WebhookHandler)

// WithUpdateReserver installs a durable update reserver. The owner
// instance tag identifies the current bot replica; leaseTTL bounds the
// processing lease for a single admission. A non-positive leaseTTL
// falls back to the accounts package default.
func WithUpdateReserver(reserver UpdateReserver, ownerInstance string, leaseTTL time.Duration) WebhookOption {
	return func(h *WebhookHandler) {
		h.reserver = reserver
		h.ownerInstance = strings.TrimSpace(ownerInstance)
		if leaseTTL > 0 {
			h.leaseTTL = leaseTTL
		}
	}
}

func NewWebhookHandler(secret string, maxBodyBytes int64, dispatcher Dispatcher, options ...WebhookOption) (*WebhookHandler, error) {
	if strings.TrimSpace(secret) == "" {
		return nil, fmt.Errorf("telegram: webhook secret is required")
	}
	if maxBodyBytes <= 0 {
		return nil, fmt.Errorf("telegram: webhook body limit must be positive")
	}
	if dispatcher == nil {
		return nil, fmt.Errorf("telegram: webhook dispatcher is required")
	}
	h := &WebhookHandler{
		secretDigest: sha256.Sum256([]byte(secret)),
		maxBodyBytes: maxBodyBytes,
		dispatcher:   dispatcher,
	}
	for _, opt := range options {
		opt(h)
	}
	return h, nil
}

func (h *WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.validSecret(r.Header.Get(telegramSecretHeader)) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if !isJSONContentType(r.Header.Get("Content-Type")) {
		http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
		return
	}
	if r.ContentLength > h.maxBodyBytes {
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
		return
	}
	update, err := h.decodeUpdate(w, r)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid update", http.StatusBadRequest)
		return
	}
	if err := validateUpdate(update); err != nil {
		http.Error(w, "invalid update", http.StatusBadRequest)
		return
	}
	// Durable update reservation short-circuits Telegram retries before
	// dispatch. When no reserver is configured (e.g. unit tests), the
	// legacy dispatch path runs unchanged.
	if h.reserver != nil {
		kind := accounts.TelegramUpdateKindUnknown
		switch {
		case update.Message != nil:
			kind = accounts.TelegramUpdateMessage
		case update.CallbackQuery != nil:
			kind = accounts.TelegramUpdateCallback
		}
		outcome, err := h.reserver.ReserveTelegramUpdate(r.Context(), update.UpdateID, kind, h.ownerInstance, h.leaseTTL)
		if err != nil {
			logWebhookReservationError(update, err)
			http.Error(w, "unable to reserve update", http.StatusServiceUnavailable)
			return
		}
		if outcome.Replay {
			slog.Info("telegram webhook replay skipped", "update_id", update.UpdateID, "update_type", telegramUpdateType(update), "operation_id", outcome.OperationID.String(), "state", outcome.State)
			// Either an active duplicate lease or a terminal record.
			// In both cases Telegram expects a 204 acknowledgement so
			// it stops retrying, and we MUST NOT dispatch again.
			w.WriteHeader(http.StatusNoContent)
			return
		}
		slog.Info("telegram webhook accepted", "update_id", update.UpdateID, "update_type", telegramUpdateType(update), "operation_id", outcome.OperationID.String())
		go h.dispatchInBackground(update, outcome.OperationID)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := h.dispatcher.DispatchTelegramUpdate(r.Context(), update); err != nil {
		logWebhookDispatchError(update, err)
		http.Error(w, "unable to process update", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *WebhookHandler) dispatchInBackground(update Update, operationID uuid.UUID) {
	// Never use the webhook request context: Telegram/Railway cancels it as
	// soon as the immediate 204 response is written.
	timeout := h.leaseTTL
	if timeout <= 0 {
		timeout = telegramDispatchTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := h.dispatchAndFinalize(ctx, update, operationID); err != nil {
		logWebhookDispatchError(update, err)
		return
	}
	slog.Info("telegram webhook completed", "update_id", update.UpdateID, "operation_id", operationID.String())
}

func telegramUpdateType(update Update) string {
	if update.Message != nil {
		return "message"
	}
	if update.CallbackQuery != nil {
		return "callback_query"
	}
	return "unknown"
}

func (h *WebhookHandler) dispatchAndFinalize(ctx context.Context, update Update, operationID uuid.UUID) error {
	err := h.dispatcher.DispatchTelegramUpdate(ctx, update)
	finalizer, ok := h.reserver.(UpdateReservationFinalizer)
	if !ok || operationID == uuid.Nil {
		return err
	}
	if err != nil {
		if finalizeErr := finalizer.FailTelegramUpdate(ctx, operationID, err.Error()); finalizeErr != nil {
			return errors.Join(err, finalizeErr)
		}
		return err
	}
	return finalizer.CompleteTelegramUpdate(ctx, operationID, "ok")
}

func logWebhookDispatchError(update Update, err error) {
	attrs := []slog.Attr{
		slog.Int64("update_id", update.UpdateID),
		slog.String("update_type", "callback_query"),
		slog.String("error", err.Error()),
	}
	if update.Message != nil {
		attrs[1] = slog.String("update_type", "message")
		attrs = append(attrs, slog.Int64("chat_id", update.Message.Chat.ID))
	} else if update.CallbackQuery != nil && update.CallbackQuery.Message != nil {
		attrs = append(attrs, slog.Int64("chat_id", update.CallbackQuery.Message.Chat.ID))
	}
	slog.LogAttrs(context.Background(), slog.LevelError, "telegram webhook dispatch failed", attrs...)
}

func logWebhookReservationError(update Update, err error) {
	attrs := []slog.Attr{
		slog.Int64("update_id", update.UpdateID),
		slog.String("error", err.Error()),
	}
	if update.Message != nil {
		attrs = append(attrs, slog.Int64("chat_id", update.Message.Chat.ID))
	} else if update.CallbackQuery != nil && update.CallbackQuery.Message != nil {
		attrs = append(attrs, slog.Int64("chat_id", update.CallbackQuery.Message.Chat.ID))
	}
	slog.LogAttrs(context.Background(), slog.LevelError, "telegram webhook reservation failed", attrs...)
}

func (h *WebhookHandler) validSecret(got string) bool {
	gotDigest := sha256.Sum256([]byte(got))
	return subtle.ConstantTimeCompare(gotDigest[:], h.secretDigest[:]) == 1
}

func (h *WebhookHandler) decodeUpdate(w http.ResponseWriter, r *http.Request) (Update, error) {
	var update Update
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, h.maxBodyBytes))
	if err := decoder.Decode(&update); err != nil {
		return Update{}, err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return Update{}, errors.New("telegram: multiple JSON values")
		}
		return Update{}, err
	}
	return update, nil
}

func validateUpdate(update Update) error {
	if update.UpdateID <= 0 {
		return errors.New("telegram: update_id is required")
	}
	if (update.Message == nil) == (update.CallbackQuery == nil) {
		return errors.New("telegram: exactly one supported update payload is required")
	}
	if update.Message != nil {
		if update.Message.Chat.ID == 0 || update.Message.From == nil || update.Message.From.ID == 0 {
			return errors.New("telegram: message sender and chat are required")
		}
		return nil
	}
	if update.CallbackQuery.ID == "" || update.CallbackQuery.From.ID == 0 || update.CallbackQuery.Message == nil || update.CallbackQuery.Message.Chat.ID == 0 {
		return errors.New("telegram: callback identity and chat are required")
	}
	return nil
}

func isJSONContentType(value string) bool {
	contentType := strings.TrimSpace(strings.ToLower(strings.Split(value, ";")[0]))
	return contentType == "application/json"
}

// Dependencies are injected by the application composition root.
type Dependencies struct {
	Accounts   AccountQuota
	Downloader *downloader.Service
	Callbacks  CallbackStore
	API        TelegramAPI
	Ready      *atomic.Bool
	// UpdateReserver, when non-nil, enforces durable Telegram update
	// reservations in the webhook ingress. Production wires this to the
	// shared accounts.Store; nil leaves the legacy dispatch path.
	UpdateReserver UpdateReserver
	// InstanceID identifies this bot replica in the reservation store.
	// An empty value falls back to a process-local placeholder.
	InstanceID string
	// UpdateLeaseTTL bounds the processing lease per update. A non-
	// positive value uses the accounts package default.
	UpdateLeaseTTL time.Duration
}

// Runtime owns the Telegram trust boundary.
type Runtime struct {
	config     Config
	api        TelegramAPI
	dispatcher *CommandDispatcher
	ready      *atomic.Bool
	reserver   UpdateReserver
	instanceID string
	leaseTTL   time.Duration
}

func NewRuntime(config Config, deps Dependencies) (*Runtime, error) {
	config = config.WithDefaults()
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if deps.Accounts == nil || deps.Downloader == nil {
		return nil, fmt.Errorf("telegram: accounts and downloader service are required")
	}
	api := deps.API
	if api == nil {
		client, err := NewClient(config.BotToken, nil)
		if err != nil {
			return nil, err
		}
		api = client
	}
	callbacks := deps.Callbacks
	if config.IsDevelopment() && callbacks == nil {
		var err error
		callbacks, err = NewDevelopmentCallbackStore(config.Environment, 10*time.Minute)
		if err != nil {
			return nil, err
		}
	}
	if callbacks == nil {
		return nil, fmt.Errorf("telegram: production requires an injected shared callback store")
	}
	dispatcher, err := NewCommandDispatcher(deps.Accounts, deps.Downloader, api, callbacks)
	if err != nil {
		return nil, err
	}
	ready := deps.Ready
	if ready == nil {
		ready = &atomic.Bool{}
	}
	instanceID := strings.TrimSpace(deps.InstanceID)
	if instanceID == "" {
		instanceID = "telegram-runtime"
	}
	return &Runtime{
		config:     config,
		api:        api,
		dispatcher: dispatcher,
		ready:      ready,
		reserver:   deps.UpdateReserver,
		instanceID: instanceID,
		leaseTTL:   deps.UpdateLeaseTTL,
	}, nil
}

// Handler exposes the webhook ingress for mounting on an external server.
func (r *Runtime) Handler() (http.Handler, error) {
	if r.config.IsDevelopment() {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "Telegram webhook not available in development mode", http.StatusServiceUnavailable)
		}), nil
	}
	options := []WebhookOption{}
	if r.reserver != nil {
		options = append(options, WithUpdateReserver(r.reserver, r.instanceID, r.leaseTTL))
	}
	return NewWebhookHandler(r.config.WebhookSecret, r.config.MaxBodyBytes, r.dispatcher, options...)
}

// SyncCommandMenu refreshes every command scope once during server startup.
// The default Indonesian menu serves as the fallback, while English and
// administrator-specific scopes receive their own localized definitions.
func (r *Runtime) SyncCommandMenu(ctx context.Context) error {
	var syncErrors []error
	record := func(err error) {
		if err != nil {
			syncErrors = append(syncErrors, err)
		}
	}

	record(r.api.SetCommands(ctx, "", commandsForLocale(LocaleIndonesian)))
	for _, locale := range []Locale{LocaleIndonesian, LocaleEnglish} {
		record(r.api.SetCommands(ctx, string(locale), commandsForLocale(locale)))
	}
	for _, userID := range r.config.AdminUserIDs {
		record(r.api.SetUserCommands(ctx, userID, "", adminCommandsForLocale(LocaleIndonesian)))
		for _, locale := range []Locale{LocaleIndonesian, LocaleEnglish} {
			record(r.api.SetUserCommands(ctx, userID, string(locale), adminCommandsForLocale(locale)))
		}
	}
	if len(syncErrors) > 0 {
		return fmt.Errorf("telegram: synchronize command menu: %w", errors.Join(syncErrors...))
	}
	return nil
}

// Run starts the runtime: registers the webhook in production or begins
// polling in development.
func (r *Runtime) Run(ctx context.Context) error {
	if r.config.IsDevelopment() {
		if err := r.api.DeleteWebhook(ctx); err != nil {
			return fmt.Errorf("telegram: delete development webhook: %w", err)
		}
		poller, err := NewPoller(r.api, r.dispatcher)
		if err != nil {
			return err
		}
		r.ready.Store(true)
		defer r.ready.Store(false)
		return poller.Run(ctx)
	}
	if err := r.api.SetWebhook(ctx, r.config.WebhookURL, r.config.WebhookSecret); err != nil {
		return fmt.Errorf("telegram: register webhook: %w", err)
	}
	r.ready.Store(true)
	defer r.ready.Store(false)
	<-ctx.Done()
	return nil
}

func adminCommandsForLocale(locale Locale) []BotCommand {
	commands := append([]BotCommand(nil), commandsForLocale(locale)...)
	if locale == LocaleEnglish {
		return append(commands, BotCommand{Command: "admin", Description: "Show bot operator status"})
	}
	return append(commands, BotCommand{Command: "admin", Description: "Tampilkan status operator bot"})
}

func commandsForLocale(locale Locale) []BotCommand {
	menus := map[Locale][]BotCommand{
		LocaleIndonesian: {
			{Command: "start", Description: "Mulai DownAria Bot"},
			{Command: "help", Description: "Daftar perintah & cara pakai"},
			{Command: "status", Description: "Cek plan & sisa kuota (reset tengah malam UTC)"},
			{Command: "link", Description: "Hubungkan akun (naikkan kuota ke 50)"},
			{Command: "unlink", Description: "Lepas akun & kembali ke kuota tamu"},
			{Command: "sd", Description: "Unduh kualitas rendah otomatis"},
			{Command: "showdesc", Description: "Tampilkan deskripsi hasil (default: off)"},
		},
		LocaleEnglish: {
			{Command: "start", Description: "Start DownAria Bot"},
			{Command: "help", Description: "Show commands & how to use"},
			{Command: "status", Description: "Check plan & remaining quota (UTC midnight reset)"},
			{Command: "link", Description: "Link account (boost quota to 50)"},
			{Command: "unlink", Description: "Unlink account & return to guest quota"},
			{Command: "sd", Description: "Automatically download low quality"},
			{Command: "showdesc", Description: "Show result descriptions (default: off)"},
		},
	}
	return menus[locale]
}

// filepathBase is a minimal cross-platform basename helper.
func filepathBase(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' || p[i] == '\\' {
			return p[i+1:]
		}
	}
	return p
}
