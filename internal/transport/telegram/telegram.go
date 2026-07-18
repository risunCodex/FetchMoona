package telegram

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"fetchmoona/internal/downloader"
)

const (
	EnvironmentDevelopment = "development"
	EnvironmentProduction  = "production"
	defaultMaxBodyBytes    = int64(1 << 20)
)

// Config is the Telegram runtime configuration. It shares the main server's
// trust boundary and HTTP listener when mounted, with a dedicated webhook secret
// and body limit.
type Config struct {
	Environment     string
	BotToken        string
	WebhookURL      string
	WebhookSecret   string
	RedisURL        string
	MaxBodyBytes    int64
	ShutdownTimeout time.Duration
}

// WithDefaults applies safe runtime defaults without inferring an environment.
func (c Config) WithDefaults() Config {
	if c.MaxBodyBytes == 0 {
		c.MaxBodyBytes = defaultMaxBodyBytes
	}
	if c.ShutdownTimeout <= 0 {
		c.ShutdownTimeout = 15 * time.Second
	}
	return c
}

// Validate rejects ambiguous environments and insecure transport choices.
// Polling is intentionally permitted only when development is explicitly set.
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

// IsDevelopment reports whether the only permitted polling environment is active.
func (c Config) IsDevelopment() bool {
	return c.Environment == EnvironmentDevelopment
}

const (
	telegramAPIBaseURL       = "https://api.telegram.org"
	telegramResponseMaxBytes = 1 << 20
)

// TelegramAPI is the narrow direct Bot API protocol used by the runtime.
type TelegramAPI interface {
	Messenger
	SetWebhook(ctx context.Context, webhookURL, secret string) error
	DeleteWebhook(ctx context.Context) error
	SetCommands(ctx context.Context, languageCode string, commands []BotCommand) error
	GetUpdates(ctx context.Context, offset int64, timeoutSeconds int) ([]Update, error)
}

// Client is a direct Telegram Bot API client. It keeps the token solely in the
// request URL construction path and never returns it in errors.
type Client struct {
	token   string
	baseURL *url.URL
	http    *http.Client
}

func NewClient(token string, httpClient *http.Client) (*Client, error) {
	if strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("telegram: bot token is required")
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 40 * time.Second}
	}
	baseURL, err := url.Parse(telegramAPIBaseURL)
	if err != nil {
		return nil, fmt.Errorf("telegram: parse API base URL: %w", err)
	}
	return &Client{token: token, baseURL: baseURL, http: httpClient}, nil
}

func (c *Client) SendMessage(ctx context.Context, chatID int64, text string) error {
	_, err := c.SendMessageID(ctx, chatID, text)
	return err
}

func (c *Client) SendMessageID(ctx context.Context, chatID int64, text string) (int64, error) {
	var msg Message
	if err := c.callInto(ctx, "sendMessage", map[string]any{
		"chat_id": chatID,
		"text":    text,
	}, &msg); err != nil {
		return 0, err
	}
	return msg.MessageID, nil
}

func (c *Client) EditMessage(ctx context.Context, chatID, messageID int64, text string) error {
	if messageID <= 0 {
		return nil
	}
	return c.call(ctx, "editMessageText", map[string]any{
		"chat_id":    chatID,
		"message_id": messageID,
		"text":       text,
	})
}

func (c *Client) DeleteMessage(ctx context.Context, chatID, messageID int64) error {
	if messageID <= 0 {
		return nil
	}
	return c.call(ctx, "deleteMessage", map[string]any{
		"chat_id":    chatID,
		"message_id": messageID,
	})
}

func (c *Client) SendChatAction(ctx context.Context, chatID int64, action string) error {
	if chatID <= 0 {
		return nil
	}
	return c.call(ctx, "sendChatAction", map[string]any{
		"chat_id": chatID,
		"action":  action,
	})
}

// SendDocument uploads one already-downloaded regular artifact. The client
// never fetches source URLs and verifies the dispatcher-provided size before
// streaming a bounded multipart body to Telegram.
func (c *Client) SendDocument(ctx context.Context, chatID int64, upload DocumentUpload) error {
	return c.SendMedia(ctx, chatID, MediaUpload{DocumentUpload: upload})
}

// SendMedia uploads a video when Telegram can render it inline, otherwise a document.
func (c *Client) SendMedia(ctx context.Context, chatID int64, upload MediaUpload) error {
	if upload.SizeBytes < 0 || upload.SizeBytes > telegramDocumentLimit || strings.TrimSpace(upload.Path) == "" {
		return fmt.Errorf("telegram: invalid media upload")
	}
	file, err := os.Open(upload.Path)
	if err != nil {
		return fmt.Errorf("telegram: open document: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	linkInfo, linkErr := os.Lstat(upload.Path)
	if err != nil || linkErr != nil || !info.Mode().IsRegular() || !linkInfo.Mode().IsRegular() || info.Size() != upload.SizeBytes {
		return fmt.Errorf("telegram: document artifact changed or is unsafe")
	}
	filename := upload.Filename
	if filename == "" {
		return fmt.Errorf("telegram: document filename is required")
	}
	reader, writerPipe := io.Pipe()
	writer := multipart.NewWriter(writerPipe)
	writeErr := make(chan error, 1)
	go func() {
		defer close(writeErr)
		if err := writer.WriteField("chat_id", strconv.FormatInt(chatID, 10)); err != nil {
			writeErr <- err
			_ = writerPipe.CloseWithError(err)
			return
		}
		if upload.Caption != "" {
			_ = writer.WriteField("caption", upload.Caption)
			_ = writer.WriteField("parse_mode", "HTML")
		}
		if len(upload.Buttons) > 0 || len(upload.CallbackButtons) > 0 || len(upload.KeyboardRows) > 0 {
			rows := upload.KeyboardRows
			if len(rows) == 0 {
				allButtons := make([]map[string]string, 0, len(upload.Buttons)+len(upload.CallbackButtons))
				for _, b := range upload.Buttons {
					allButtons = append(allButtons, map[string]string{"text": b.Text, "url": b.URL})
				}
				for _, b := range upload.CallbackButtons {
					allButtons = append(allButtons, map[string]string{"text": b.Text, "callback_data": b.CallbackData})
				}
				// Group into rows of up to 2 buttons per row.
				rows = make([][]InlineButton, 0, (len(allButtons)+1)/2)
				for i := 0; i < len(allButtons); i += 2 {
					end := i + 2
					if end > len(allButtons) {
						end = len(allButtons)
					}
					bucket := make([]InlineButton, 0, end-i)
					for _, raw := range allButtons[i:end] {
						bucket = append(bucket, InlineButton{Text: raw["text"], URL: raw["url"], CallbackData: raw["callback_data"]})
					}
					rows = append(rows, bucket)
				}
			}
			encoded := make([][]map[string]string, len(rows))
			for i, row := range rows {
				encoded[i] = make([]map[string]string, 0, len(row))
				for _, b := range row {
					switch {
					case b.URL != "":
						encoded[i] = append(encoded[i], map[string]string{"text": b.Text, "url": b.URL})
					case b.CallbackData != "":
						encoded[i] = append(encoded[i], map[string]string{"text": b.Text, "callback_data": b.CallbackData})
					}
				}
			}
			markup, marshalErr := json.Marshal(map[string]any{"inline_keyboard": encoded})
			if marshalErr != nil {
				writeErr <- marshalErr
				_ = writerPipe.CloseWithError(marshalErr)
				return
			}
			_ = writer.WriteField("reply_markup", string(markup))
		}
		field := "document"
		if upload.Video {
			field = "video"
		}
		part, err := writer.CreateFormFile(field, filename)
		if err == nil {
			_, err = io.Copy(part, io.LimitReader(file, telegramDocumentLimit+1))
		}
		if err == nil {
			err = writer.Close()
		}
		if err != nil {
			writeErr <- err
			_ = writerPipe.CloseWithError(err)
			return
		}
		_ = writerPipe.Close()
	}()
	method := "sendDocument"
	if upload.Video {
		method = "sendVideo"
	}
	requestErr := c.callMultipart(ctx, method, reader, writer.FormDataContentType())
	_ = reader.Close()
	if err := <-writeErr; err != nil {
		return fmt.Errorf("telegram: encode document payload: %w", err)
	}
	return requestErr
}

func (c *Client) SendFallbackButton(ctx context.Context, chatID int64, text, callbackData string) error {
	if len(callbackData) > 64 {
		return fmt.Errorf("telegram: callback data exceeds Telegram's 64-byte limit")
	}
	return c.call(ctx, "sendMessage", map[string]any{
		"chat_id": chatID,
		"text":    text,
		"reply_markup": map[string]any{
			"inline_keyboard": [][]map[string]string{{{
				"text":          "Continue",
				"callback_data": callbackData,
			}}},
		},
	})
}

func (c *Client) SendMenuButtons(ctx context.Context, chatID int64, text string, buttons []CallbackButton) error {
	if len(buttons) == 0 {
		return c.SendMessage(ctx, chatID, text)
	}
	row := make([]map[string]string, 0, len(buttons))
	for _, button := range buttons {
		if strings.TrimSpace(button.Text) == "" || len(button.CallbackData) == 0 || len(button.CallbackData) > 64 {
			return fmt.Errorf("telegram: invalid menu callback button")
		}
		row = append(row, map[string]string{"text": button.Text, "callback_data": button.CallbackData})
	}
	return c.call(ctx, "sendMessage", map[string]any{
		"chat_id": chatID,
		"text":    text,
		"reply_markup": map[string]any{
			"inline_keyboard": [][]map[string]string{row},
		},
	})
}

func (c *Client) SendQualityButtons(ctx context.Context, chatID int64, text string, buttons []CallbackButton, extras ...URLButton) error {
	if len(buttons) == 0 || len(buttons) > telegramAlbumItemLimit {
		return fmt.Errorf("telegram: quality button count must be 1 to %d", telegramAlbumItemLimit)
	}
	keyboard := make([][]map[string]string, 0, 1+len(extras))
	row := make([]map[string]string, 0, len(buttons)+len(extras))
	for _, button := range buttons {
		if strings.TrimSpace(button.Text) == "" || len(button.CallbackData) == 0 || len(button.CallbackData) > 64 {
			return fmt.Errorf("telegram: invalid quality callback button")
		}
		row = append(row, map[string]string{"text": button.Text, "callback_data": button.CallbackData})
	}
	for _, extra := range extras {
		if strings.TrimSpace(extra.Text) == "" || strings.TrimSpace(extra.URL) == "" {
			continue
		}
		row = append(row, map[string]string{"text": extra.Text, "url": extra.URL})
	}
	keyboard = append(keyboard, row)
	return c.call(ctx, "sendMessage", map[string]any{"chat_id": chatID, "text": text, "reply_markup": map[string]any{"inline_keyboard": keyboard}})
}

func (c *Client) AnswerCallback(ctx context.Context, callbackID, text string) error {
	return c.call(ctx, "answerCallbackQuery", map[string]any{
		"callback_query_id": callbackID,
		"text":              text,
	})
}

func (c *Client) SetWebhook(ctx context.Context, webhookURL, secret string) error {
	return c.call(ctx, "setWebhook", map[string]any{
		"url":          webhookURL,
		"secret_token": secret,
		"allowed_updates": []string{
			"message",
			"callback_query",
		},
		"drop_pending_updates": false,
	})
}

func (c *Client) DeleteWebhook(ctx context.Context) error {
	return c.call(ctx, "deleteWebhook", map[string]any{"drop_pending_updates": false})
}

// BotCommand is one command-menu entry registered with Telegram.
type BotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

func (c *Client) SetCommands(ctx context.Context, languageCode string, commands []BotCommand) error {
	return c.call(ctx, "setMyCommands", map[string]any{
		"commands":      commands,
		"language_code": languageCode,
	})
}

func (c *Client) SetChatCommands(ctx context.Context, chatID int64, commands []BotCommand) error {
	return c.call(ctx, "setMyCommands", map[string]any{
		"commands": commands,
		"scope": map[string]any{
			"type":    "chat",
			"chat_id": chatID,
		},
	})
}

func (c *Client) GetUpdates(ctx context.Context, offset int64, timeoutSeconds int) ([]Update, error) {
	var updates []Update
	if err := c.callInto(ctx, "getUpdates", map[string]any{
		"offset":          offset,
		"timeout":         timeoutSeconds,
		"allowed_updates": []string{"message", "callback_query"},
	}, &updates); err != nil {
		return nil, err
	}
	return updates, nil
}

func (c *Client) call(ctx context.Context, method string, body any) error {
	return c.callInto(ctx, method, body, nil)
}

func (c *Client) callMultipart(ctx context.Context, method string, body io.Reader, contentType string) error {
	return c.callRequest(ctx, method, body, contentType, nil)
}

func (c *Client) callInto(ctx context.Context, method string, body, result any) error {
	encoded, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("telegram: encode %s request: %w", method, err)
	}
	return c.callRequest(ctx, method, bytes.NewReader(encoded), "application/json", result)
}

func (c *Client) callRequest(ctx context.Context, method string, body io.Reader, contentType string, result any) error {
	endpoint := c.baseURL.JoinPath("bot"+c.token, method)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), body)
	if err != nil {
		return fmt.Errorf("telegram: create %s request: %w", method, err)
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("telegram: %s request failed: %w", method, err)
	}
	defer resp.Body.Close()

	decoder := json.NewDecoder(io.LimitReader(resp.Body, telegramResponseMaxBytes))
	var envelope struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
		ErrorCode   int             `json:"error_code"`
	}
	if err := decoder.Decode(&envelope); err != nil {
		return fmt.Errorf("telegram: decode %s response: %w", method, err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices || !envelope.OK {
		if envelope.ErrorCode != 0 {
			return fmt.Errorf("telegram: %s rejected with status %d", method, envelope.ErrorCode)
		}
		return fmt.Errorf("telegram: %s rejected with HTTP status %d", method, resp.StatusCode)
	}
	if result != nil && len(envelope.Result) > 0 {
		if err := json.Unmarshal(envelope.Result, result); err != nil {
			return fmt.Errorf("telegram: decode %s result: %w", method, err)
		}
	}
	return nil
}

// Poller continuously retrieves updates only after development-mode webhook
// deletion. It advances the offset after each update, including rejected input,
// so malformed individual updates cannot pin the poll loop forever.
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

// ParseRetryAfter accepts only Telegram's numeric Retry-After format. It is
// exposed for adapters that choose to apply API backoff policies.
func ParseRetryAfter(value string) (time.Duration, bool) {
	seconds, err := strconv.Atoi(value)
	if err != nil || seconds < 0 {
		return 0, false
	}
	return time.Duration(seconds) * time.Second, true
}

const telegramSecretHeader = "X-Telegram-Bot-Api-Secret-Token"

// Update is the subset of Telegram's documented update DTO needed by this
// runtime. Webhook registration limits allowed updates to message and callback
// query, so unknown fields are rejected instead of silently ignored.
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

// MessageEntity covers Telegram's bot-command entity as well as other textual
// entities that Telegram may attach to an otherwise valid command message.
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

// WebhookHandler accepts Telegram webhook updates at a dedicated ingress.
type WebhookHandler struct {
	secretDigest [sha256.Size]byte
	maxBodyBytes int64
	dispatcher   Dispatcher
}

func NewWebhookHandler(secret string, maxBodyBytes int64, dispatcher Dispatcher) (*WebhookHandler, error) {
	if strings.TrimSpace(secret) == "" {
		return nil, fmt.Errorf("telegram: webhook secret is required")
	}
	if maxBodyBytes <= 0 {
		return nil, fmt.Errorf("telegram: webhook body limit must be positive")
	}
	if dispatcher == nil {
		return nil, fmt.Errorf("telegram: webhook dispatcher is required")
	}
	return &WebhookHandler{secretDigest: sha256.Sum256([]byte(secret)), maxBodyBytes: maxBodyBytes, dispatcher: dispatcher}, nil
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
	if err := h.dispatcher.DispatchTelegramUpdate(r.Context(), update); err != nil {
		http.Error(w, "unable to process update", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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

// Dependencies are injected by the application composition root. The Telegram
// runtime cannot operate without account/quota and shared media adapters.
type Dependencies struct {
	Accounts   AccountQuota
	Downloader *downloader.Service
	Callbacks  CallbackStore
	API        TelegramAPI
	Ready      *atomic.Bool
}

// Runtime owns the Telegram trust boundary. It can run its own HTTP server
// or expose a handler for mounting on an external server.
type Runtime struct {
	config     Config
	api        TelegramAPI
	dispatcher *CommandDispatcher
	ready      *atomic.Bool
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
	return &Runtime{config: config, api: api, dispatcher: dispatcher, ready: ready}, nil
}

// Handler exposes only the (in production) guarded webhook endpoint for
// mounting on an external server. Liveness/readiness are provided by the
// hosting server.
func (r *Runtime) Handler() (http.Handler, error) {
	if r.config.IsDevelopment() {
		// Development mode uses polling; no webhook handler needed.
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "Telegram webhook not available in development mode", http.StatusServiceUnavailable)
		}), nil
	}
	webhook, err := NewWebhookHandler(r.config.WebhookSecret, r.config.MaxBodyBytes, r.dispatcher)
	if err != nil {
		return nil, err
	}
	return webhook, nil
}

func commandsForLocale(locale Locale) []BotCommand {
	menus := map[Locale][]BotCommand{
		LocaleIndonesian: {
			{Command: "start", Description: "Mulai DownAria Bot"},
			{Command: "help", Description: "Daftar perintah & cara pakai"},
			{Command: "status", Description: "Cek plan & sisa kuota (reset 6 jam)"},
			{Command: "link", Description: "Hubungkan akun (naikkan kuota ke 50)"},
			{Command: "unlink", Description: "Lepas akun & kembali ke kuota tamu"},
			{Command: "dl", Description: "Unduh media dari URL"},
		},
		LocaleEnglish: {
			{Command: "start", Description: "Start DownAria Bot"},
			{Command: "help", Description: "Show commands & how to use"},
			{Command: "status", Description: "Check plan & remaining quota (6h reset)"},
			{Command: "link", Description: "Link account (boost quota to 50)"},
			{Command: "unlink", Description: "Unlink account & return to guest quota"},
			{Command: "dl", Description: "Download media from a URL"},
		},
	}
	return menus[locale]
}

func registerCommandMenus(ctx context.Context, api TelegramAPI) error {
	// Set default (no-language) commands first so every client locale gets a
	// menu immediately on first contact, before any language-specific scope
	// is resolved.
	if err := api.SetCommands(ctx, "", commandsForLocale(LocaleIndonesian)); err != nil {
		return fmt.Errorf("telegram: register default command menu: %w", err)
	}
	for _, locale := range []Locale{LocaleIndonesian, LocaleEnglish} {
		if err := api.SetCommands(ctx, string(locale), commandsForLocale(locale)); err != nil {
			return fmt.Errorf("telegram: register %s command menu: %w", locale, err)
		}
	}
	return nil
}

// Run starts the Telegram runtime: registers the production webhook or
// SyncCommandMenu calls Telegrams setMyCommands for all supported locales
// so the bot's command menu is always up to date after a deploy.
func (r *Runtime) SyncCommandMenu(ctx context.Context) error {
	return registerCommandMenus(ctx, r.api)
}

// Run tears down any stale webhook (development) or registers it (production),
// removes it for development polling, and starts the poller in development.
// When mounted on an external server, the caller is responsible for
// graceful shutdown and context cancellation.
func (r *Runtime) Run(ctx context.Context) error {
	// Command-menu synchronization is presentation-only. A transient Telegram
	// API rejection must never disable webhook registration or polling.
	_ = r.SyncCommandMenu(ctx)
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

	// Production: register webhook
	if err := r.api.SetWebhook(ctx, r.config.WebhookURL, r.config.WebhookSecret); err != nil {
		return fmt.Errorf("telegram: register webhook: %w", err)
	}
	r.ready.Store(true)
	defer r.ready.Store(false)

	<-ctx.Done()
	return nil
}
