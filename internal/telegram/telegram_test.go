package telegram

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type recordingDispatcher struct {
	updates []Update
}

func (d *recordingDispatcher) DispatchTelegramUpdate(_ context.Context, update Update) error {
	d.updates = append(d.updates, update)
	return nil
}

func TestConfigValidate(t *testing.T) {
	production := Config{
		Environment:   EnvironmentProduction,
		BotToken:      "token",
		WebhookURL:    "https://bot.example.test/webhook",
		WebhookSecret: strings.Repeat("s", 32),
		RedisURL:      "redis://cache.example.test:6379/0",
	}
	if err := production.Validate(); err != nil {
		t.Fatalf("valid production config rejected: %v", err)
	}

	tests := []struct {
		name string
		cfg  Config
	}{
		{
			name: "environment must be explicit",
			cfg:  Config{BotToken: "token"},
		},
		{
			name: "production needs webhook secret",
			cfg: Config{
				Environment: EnvironmentProduction,
				BotToken:    "token",
				WebhookURL:  "https://bot.example.test/webhook",
				RedisURL:    "redis://cache.example.test:6379/0",
			},
		},
		{
			name: "production needs redis",
			cfg: Config{
				Environment:   EnvironmentProduction,
				BotToken:      "token",
				WebhookURL:    "https://bot.example.test/webhook",
				WebhookSecret: strings.Repeat("s", 32),
			},
		},
		{
			name: "production secret must be Telegram compatible",
			cfg: Config{
				Environment:   EnvironmentProduction,
				BotToken:      "token",
				WebhookURL:    "https://bot.example.test/webhook",
				WebhookSecret: strings.Repeat("!", 32),
				RedisURL:      "redis://cache.example.test:6379/0",
			},
		},
		{
			name: "production needs HTTPS webhook",
			cfg: Config{
				Environment:   EnvironmentProduction,
				BotToken:      "token",
				WebhookURL:    "http://bot.example.test/webhook",
				WebhookSecret: strings.Repeat("s", 32),
				RedisURL:      "redis://cache.example.test:6379/0",
			},
		},
		{
			name: "development forbids webhook",
			cfg: Config{
				Environment: EnvironmentDevelopment,
				BotToken:    "token",
				WebhookURL:  "https://bot.example.test/webhook",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.cfg.Validate(); err == nil {
				t.Fatal("invalid configuration was accepted")
			}
		})
	}

	if err := (Config{Environment: EnvironmentDevelopment, BotToken: "token"}).Validate(); err != nil {
		t.Fatalf("explicit development polling config rejected: %v", err)
	}
}

func TestWebhookRejectsUntrustedAndInvalidRequests(t *testing.T) {
	dispatcher := &recordingDispatcher{}
	handler, err := NewWebhookHandler("secret", 128, dispatcher)
	if err != nil {
		t.Fatalf("new handler: %v", err)
	}
	valid := `{"update_id":1,"message":{"message_id":1,"chat":{"id":2},"from":{"id":3},"text":"/start"}}`

	tests := []struct {
		name        string
		method      string
		secret      string
		contentType string
		body        string
		wantStatus  int
	}{
		{name: "method", method: http.MethodGet, wantStatus: http.StatusMethodNotAllowed},
		{name: "secret", method: http.MethodPost, secret: "wrong", contentType: "application/json", body: valid, wantStatus: http.StatusForbidden},
		{name: "oversize", method: http.MethodPost, secret: "secret", contentType: "application/json", body: strings.Repeat("x", 129), wantStatus: http.StatusRequestEntityTooLarge},
		{name: "malformed", method: http.MethodPost, secret: "secret", contentType: "application/json", body: `{`, wantStatus: http.StatusBadRequest},
		{name: "unknown field", method: http.MethodPost, secret: "secret", contentType: "application/json", body: `{"update_id":1,"unexpected":true,"message":{"message_id":1,"chat":{"id":2},"from":{"id":3}}}`, wantStatus: http.StatusNoContent},
		{name: "content type", method: http.MethodPost, secret: "secret", contentType: "text/plain", body: valid, wantStatus: http.StatusUnsupportedMediaType},
		{name: "valid", method: http.MethodPost, secret: "secret", contentType: "application/json", body: valid, wantStatus: http.StatusNoContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "/webhook/telegram", strings.NewReader(tt.body))
			if tt.secret != "" {
				req.Header.Set(telegramSecretHeader, tt.secret)
			}
			if tt.contentType != "" {
				req.Header.Set("Content-Type", tt.contentType)
			}
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d", res.Code, tt.wantStatus)
			}
		})
	}
	if len(dispatcher.updates) != 2 {
		t.Fatalf("dispatched %d updates, want exactly two (valid + unknown field)", len(dispatcher.updates))
	}
}

func TestDevelopmentCallbackStoreOwnerReplayAndExpiry(t *testing.T) {
	store, err := NewDevelopmentCallbackStore(EnvironmentDevelopment, time.Minute)
	if err != nil {
		t.Fatalf("new development store: %v", err)
	}
	now := time.Date(2026, 7, 11, 12, 0, 0, 0, time.UTC)
	store.(*memoryCallbackStore).setNowForTest(func() time.Time { return now })
	action := CallbackAction{Fallback: &FallbackAction{AssetID: "asset_1", Reference: "delivery_1"}}
	token, err := store.Issue(context.Background(), 100, action)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if _, err := store.Consume(context.Background(), 101, token); !errors.Is(err, ErrCallbackOwner) {
		t.Fatalf("wrong owner error = %v, want ErrCallbackOwner", err)
	}
	consumed, err := store.Consume(context.Background(), 100, token)
	if err != nil || consumed.Fallback == nil || consumed.Fallback.AssetID != "asset_1" {
		t.Fatalf("owner consume = %#v, %v", consumed, err)
	}
	if _, err := store.Consume(context.Background(), 100, token); !errors.Is(err, ErrCallbackReplay) {
		t.Fatalf("replay error = %v, want ErrCallbackReplay", err)
	}

	expiring, err := store.Issue(context.Background(), 100, action)
	if err != nil {
		t.Fatalf("issue expiring callback: %v", err)
	}
	now = now.Add(time.Minute)
	if _, err := store.Consume(context.Background(), 100, expiring); !errors.Is(err, ErrCallbackExpired) {
		t.Fatalf("expiry error = %v, want ErrCallbackExpired", err)
	}
	if _, err := NewDevelopmentCallbackStore(EnvironmentProduction, time.Minute); err == nil {
		t.Fatal("production accepted in-memory callback store")
	}
}

type deliveryAccounts struct{}

func (deliveryAccounts) ReserveLink(context.Context, Actor) (Account, Quota, error) {
	return Account{ID: "account_opaque"}, Quota{}, nil
}
func (deliveryAccounts) Status(context.Context, Actor) (Account, Quota, error) {
	return Account{ID: "account_opaque"}, Quota{}, nil
}
func (deliveryAccounts) LinkIdentity(context.Context, Actor, string) (Account, error) {
	return Account{ID: "account_opaque"}, nil
}
func (deliveryAccounts) UnlinkIdentity(context.Context, Actor) error { return nil }

type deliveryMedia struct{ result LinkResult }

func (m deliveryMedia) ProcessTelegramLink(context.Context, Account, LinkRequest) (LinkResult, error) {
	return m.result, nil
}

type recordingMessenger struct {
	uploads   []DocumentUpload
	fallbacks []string
	messages  []string
	quality   [][]CallbackButton
	answers   []string
	err       error
}

func (m *recordingMessenger) SendMessage(_ context.Context, _ int64, text string) error {
	m.messages = append(m.messages, text)
	return m.err
}
func (m *recordingMessenger) SendDocument(_ context.Context, _ int64, upload DocumentUpload) error {
	m.uploads = append(m.uploads, upload)
	return m.err
}
func (m *recordingMessenger) SendFallbackButton(_ context.Context, _ int64, _ string, data string) error {
	m.fallbacks = append(m.fallbacks, data)
	return m.err
}
func (m *recordingMessenger) SendQualityButtons(_ context.Context, _ int64, _ string, buttons []CallbackButton) error {
	m.quality = append(m.quality, buttons)
	return m.err
}
func (m *recordingMessenger) AnswerCallback(_ context.Context, _ string, text string) error {
	m.answers = append(m.answers, text)
	return m.err
}

func telegramLinkUpdate() Update {
	return Update{UpdateID: 1, Message: &Message{Chat: Chat{ID: 9}, From: &User{ID: 7}, Text: "/dl https://post.example.test/item"}}
}

func TestCommandDispatcherDeliversUploadAndCleansArtifact(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(path, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, _ := NewDevelopmentCallbackStore(EnvironmentDevelopment, time.Minute)
	messenger := &recordingMessenger{}
	dispatcher, err := NewCommandDispatcher(deliveryAccounts{}, deliveryMedia{result: LinkResult{Assets: []MediaAsset{{ID: "asset", Filename: "clip.mp4", ContentType: "video/mp4", SizeBytes: 5, UploadPath: path}}}}, messenger, store)
	if err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.DispatchTelegramUpdate(context.Background(), telegramLinkUpdate()); err != nil {
		t.Fatal(err)
	}
	if len(messenger.uploads) != 1 || messenger.uploads[0].Path != path {
		t.Fatalf("uploads = %#v", messenger.uploads)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("artifact was not cleaned: %v", err)
	}
	if len(messenger.messages) != 0 {
		t.Fatalf("title-only response = %#v", messenger.messages)
	}
}

func TestCommandDispatcherUsesOpaqueFallbackForOversize(t *testing.T) {
	store, _ := NewDevelopmentCallbackStore(EnvironmentDevelopment, time.Minute)
	messenger := &recordingMessenger{}
	dispatcher, err := NewCommandDispatcher(deliveryAccounts{}, deliveryMedia{result: LinkResult{Assets: []MediaAsset{{ID: "asset", Filename: "clip.mp4", SizeBytes: telegramDocumentLimit + 1, FallbackReference: "download:opaque"}}}}, messenger, store)
	if err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.DispatchTelegramUpdate(context.Background(), telegramLinkUpdate()); err != nil {
		t.Fatal(err)
	}
	if len(messenger.uploads) != 0 || len(messenger.fallbacks) != 1 || !strings.HasPrefix(messenger.fallbacks[0], fallbackCallbackPrefix) {
		t.Fatalf("delivery = %#v %#v", messenger.uploads, messenger.fallbacks)
	}
	if strings.Contains(messenger.fallbacks[0], "download:opaque") || strings.Contains(messenger.fallbacks[0], "account_opaque") {
		t.Fatalf("callback leaks internal data: %q", messenger.fallbacks[0])
	}
	callback := Update{UpdateID: 2, CallbackQuery: &CallbackQuery{ID: "cb", From: User{ID: 8}, Message: &Message{Chat: Chat{ID: 9}}}}
	callback.CallbackQuery.Data = messenger.fallbacks[0]
	if err := dispatcher.DispatchTelegramUpdate(context.Background(), callback); err != nil {
		t.Fatal(err)
	}
	if len(messenger.answers) == 0 || messenger.answers[len(messenger.answers)-1] != localized(LocaleEnglish, copyCallbackInvalid) {
		t.Fatalf("wrong-owner response = %#v", messenger.answers)
	}
	callback.CallbackQuery.From.ID = 7
	if err := dispatcher.DispatchTelegramUpdate(context.Background(), callback); err != nil {
		t.Fatal(err)
	}
	if err := dispatcher.DispatchTelegramUpdate(context.Background(), callback); err != nil {
		t.Fatal(err)
	}
	if got := messenger.answers[len(messenger.answers)-1]; got != localized(LocaleEnglish, copyCallbackInvalid) {
		t.Fatalf("replay response = %q", got)
	}
}

func TestClientSendDocumentStreamsBoundedMultipart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(path, []byte("media"), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendDocument") {
			t.Fatalf("path = %s", r.URL.Path)
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Fatal(err)
		}
		var document string
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if part.FormName() == "document" {
				bytes, _ := io.ReadAll(part)
				document = string(bytes)
			}
		}
		if document != "media" {
			t.Fatalf("document = %q", document)
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer server.Close()
	client, err := NewClient("token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	client.baseURL, _ = url.Parse(server.URL)
	if err := client.SendDocument(context.Background(), 9, DocumentUpload{Filename: "clip.mp4", SizeBytes: 5, Path: path}); err != nil {
		t.Fatal(err)
	}
	if err := client.SendDocument(context.Background(), 9, DocumentUpload{Filename: "clip.mp4", SizeBytes: telegramDocumentLimit + 1, Path: path}); err == nil {
		t.Fatal("oversize upload accepted")
	}
}

func TestPlanDeliveryBuildsSafeFallback(t *testing.T) {
	fallback, err := PlanDelivery(MediaAsset{
		ID:                "asset_1",
		Filename:          "../../clip.mp4",
		SizeBytes:         telegramDocumentLimit + 1,
		FallbackReference: "delivery_opaque_123",
	})
	if err != nil {
		t.Fatalf("plan safe fallback: %v", err)
	}
	if fallback.Kind != DeliveryFallback || fallback.Fallback == nil || fallback.Fallback.Reference != "delivery_opaque_123" {
		t.Fatalf("unexpected fallback plan: %#v", fallback)
	}
	if fallback.Filename != "clip.mp4" {
		t.Fatalf("sanitized filename = %q, want clip.mp4", fallback.Filename)
	}

	if _, err := PlanDelivery(MediaAsset{
		ID:                "asset_2",
		Filename:          "clip.mp4",
		SizeBytes:         telegramDocumentLimit + 1,
		FallbackReference: "https://cdn.example.test/secret",
	}); err == nil {
		t.Fatal("raw CDN URL accepted as fallback reference")
	}

	upload, err := PlanDelivery(MediaAsset{ID: "asset_3", Filename: "clip.mp4", SizeBytes: telegramDocumentLimit})
	if err != nil || upload.Kind != DeliveryUpload || upload.Fallback != nil {
		t.Fatalf("direct upload plan = %#v, %v", upload, err)
	}
}
