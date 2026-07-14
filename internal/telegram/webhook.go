package telegram

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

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
	return hmac.Equal(gotDigest[:], h.secretDigest[:])
}

func (h *WebhookHandler) decodeUpdate(w http.ResponseWriter, r *http.Request) (Update, error) {
	var update Update
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, h.maxBodyBytes))
	decoder.DisallowUnknownFields()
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
