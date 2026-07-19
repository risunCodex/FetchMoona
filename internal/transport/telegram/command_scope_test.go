package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"gopkg.in/telebot.v4"
)

func TestSetUserCommandsUsesPrivateChatScope(t *testing.T) {
	var payload telebot.CommandParams
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/botToken/setMyCommands" {
			t.Errorf("Telegram method path = %q, want /botToken/setMyCommands", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode command payload: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	}))
	defer server.Close()

	bot, err := telebot.NewBot(telebot.Settings{Token: "Token", URL: server.URL, Client: server.Client(), Offline: true})
	if err != nil {
		t.Fatalf("NewBot() error = %v", err)
	}
	client := &Client{bot: bot}
	if err := client.SetUserCommands(context.Background(), 5075765463, "id", []BotCommand{{Command: "admin", Description: "Status operator"}}); err != nil {
		t.Fatalf("SetUserCommands() error = %v", err)
	}
	if payload.Scope == nil || payload.Scope.Type != telebot.CommandScopeChat || payload.Scope.ChatID != 5075765463 || payload.Scope.UserID != 0 {
		t.Fatalf("scope = %#v, want private chat scope for 5075765463", payload.Scope)
	}
}
