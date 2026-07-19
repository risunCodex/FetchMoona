package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"gopkg.in/telebot.v4"
)

func TestSendMessageKeepsStatusTextPlain(t *testing.T) {
	form := captureTelegramRequest(t, func(client *Client) error {
		return client.SendMessage(context.Background(), 7, "**Done** <safe>")
	})
	if got, want := form["text"], "**Done** <safe>"; got != want {
		t.Fatalf("message text = %q, want %q", got, want)
	}
	if got := form["parse_mode"]; got != "" {
		t.Fatalf("parse_mode = %q, want no parse mode", got)
	}
}

func TestSendMenuButtonsKeepsMenuTextPlain(t *testing.T) {
	form := captureTelegramRequest(t, func(client *Client) error {
		return client.SendMenuButtons(context.Background(), 7, "Choose **quality**", []CallbackButton{{Text: "HD", CallbackData: "quality:token"}})
	})
	if got, want := form["text"], "Choose **quality**"; got != want {
		t.Fatalf("message text = %q, want %q", got, want)
	}
	if got := form["parse_mode"]; got != "" {
		t.Fatalf("parse_mode = %q, want no parse mode", got)
	}
}

func captureTelegramRequest(t *testing.T, send func(*Client) error) map[string]string {
	t.Helper()
	var got map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/botToken/sendMessage" {
			t.Errorf("Telegram method path = %q, want /botToken/sendMessage", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode JSON payload: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1,"date":0,"chat":{"id":7,"type":"private"}}}`))
	}))
	defer server.Close()

	bot, err := telebot.NewBot(telebot.Settings{Token: "Token", URL: server.URL, Client: server.Client(), Offline: true})
	if err != nil {
		t.Fatalf("NewBot() error = %v", err)
	}
	if err := send(&Client{bot: bot}); err != nil {
		t.Fatalf("send() error = %v", err)
	}
	return got
}
