package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	telegramAPIBaseURL       = "https://api.telegram.org"
	telegramResponseMaxBytes = 1 << 20
)

// TelegramAPI is the narrow direct Bot API protocol used by the runtime.
type TelegramAPI interface {
	Messenger
	SetWebhook(ctx context.Context, webhookURL, secret string) error
	DeleteWebhook(ctx context.Context) error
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
	return c.call(ctx, "sendMessage", map[string]any{
		"chat_id": chatID,
		"text":    text,
	})
}

// SendDocument uploads one already-downloaded regular artifact. The client
// never fetches source URLs and verifies the dispatcher-provided size before
// streaming a bounded multipart body to Telegram.
func (c *Client) SendDocument(ctx context.Context, chatID int64, upload DocumentUpload) error {
	if upload.SizeBytes < 0 || upload.SizeBytes > telegramDocumentLimit || strings.TrimSpace(upload.Path) == "" {
		return fmt.Errorf("telegram: invalid document upload")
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
		part, err := writer.CreateFormFile("document", filename)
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
	requestErr := c.callMultipart(ctx, "sendDocument", reader, writer.FormDataContentType())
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

func (c *Client) SendQualityButtons(ctx context.Context, chatID int64, text string, buttons []CallbackButton) error {
	if len(buttons) == 0 || len(buttons) > telegramAlbumItemLimit {
		return fmt.Errorf("telegram: quality button count must be 1 to %d", telegramAlbumItemLimit)
	}
	keyboard := make([][]map[string]string, 0, len(buttons))
	for _, button := range buttons {
		if strings.TrimSpace(button.Text) == "" || len(button.CallbackData) == 0 || len(button.CallbackData) > 64 {
			return fmt.Errorf("telegram: invalid quality callback button")
		}
		keyboard = append(keyboard, []map[string]string{{"text": button.Text, "callback_data": button.CallbackData}})
	}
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
