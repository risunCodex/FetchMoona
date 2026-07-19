package telegram

import (
	"context"
	"testing"
)

type hideQuoteAccountsFake struct {
	hideQuote bool
	setTo     []bool
}

func (f *hideQuoteAccountsFake) ResolveLocale(_ context.Context, actor Actor) (Locale, error) {
	return actor.Locale, nil
}
func (f *hideQuoteAccountsFake) ResolveHideQuote(context.Context, Actor) (bool, error) {
	return f.hideQuote, nil
}
func (f *hideQuoteAccountsFake) SetLocale(context.Context, Actor, Locale) error { return nil }
func (f *hideQuoteAccountsFake) SetHideQuote(_ context.Context, _ Actor, hide bool) error {
	f.hideQuote = hide
	f.setTo = append(f.setTo, hide)
	return nil
}
func (*hideQuoteAccountsFake) ReserveLink(context.Context, Actor) (Account, Quota, error) {
	return Account{}, Quota{}, nil
}
func (*hideQuoteAccountsFake) Status(context.Context, Actor) (Account, Quota, error) {
	return Account{}, Quota{}, nil
}
func (*hideQuoteAccountsFake) LinkIdentity(context.Context, Actor, string) (Account, error) {
	return Account{}, nil
}
func (*hideQuoteAccountsFake) UnlinkIdentity(context.Context, Actor) error { return nil }

type hideQuoteMessengerFake struct{ messages []string }

func (f *hideQuoteMessengerFake) SendMessage(_ context.Context, _ int64, text string) error {
	f.messages = append(f.messages, text)
	return nil
}
func (*hideQuoteMessengerFake) SendMessageID(context.Context, int64, string) (int64, error) {
	return 0, nil
}
func (*hideQuoteMessengerFake) EditMessage(context.Context, int64, int64, string) error { return nil }
func (*hideQuoteMessengerFake) DeleteMessage(context.Context, int64, int64) error       { return nil }
func (*hideQuoteMessengerFake) SendChatAction(context.Context, int64, string) error     { return nil }
func (*hideQuoteMessengerFake) SendMedia(context.Context, int64, MediaUpload) error     { return nil }
func (*hideQuoteMessengerFake) SendMediaAlbum(context.Context, int64, MediaAlbumUpload) error {
	return nil
}
func (*hideQuoteMessengerFake) SendFallbackButton(context.Context, int64, string, string) error {
	return nil
}
func (*hideQuoteMessengerFake) SendMenuButtons(context.Context, int64, string, []CallbackButton) error {
	return nil
}
func (*hideQuoteMessengerFake) SendQualityButtons(context.Context, int64, string, []CallbackButton, ...URLButton) error {
	return nil
}
func (*hideQuoteMessengerFake) AnswerCallback(context.Context, string, string) error { return nil }

func TestHideQuoteCommandTogglesPersistentPreference(t *testing.T) {
	accounts := &hideQuoteAccountsFake{}
	messenger := &hideQuoteMessengerFake{}
	dispatcher := &CommandDispatcher{accounts: accounts, messenger: messenger}
	update := Update{UpdateID: 1, Message: &Message{Chat: Chat{ID: 42}, From: &User{ID: 42, LanguageCode: "en"}, Text: "/hidequote"}}

	if err := dispatcher.DispatchTelegramUpdate(context.Background(), update); err != nil {
		t.Fatalf("first /hidequote error = %v", err)
	}
	if !accounts.hideQuote || len(accounts.setTo) != 1 || !accounts.setTo[0] {
		t.Fatalf("first /hidequote preference = %#v, want enabled", accounts.setTo)
	}
	if len(messenger.messages) != 1 || messenger.messages[0] != localized(LocaleEnglish, copyHideQuoteEnabled) {
		t.Fatalf("first /hidequote response = %#v, want enabled confirmation", messenger.messages)
	}

	if err := dispatcher.DispatchTelegramUpdate(context.Background(), update); err != nil {
		t.Fatalf("second /hidequote error = %v", err)
	}
	if accounts.hideQuote || len(accounts.setTo) != 2 || accounts.setTo[1] {
		t.Fatalf("second /hidequote preference = %#v, want disabled", accounts.setTo)
	}
	if got := messenger.messages[1]; got != localized(LocaleEnglish, copyHideQuoteDisabled) {
		t.Fatalf("second /hidequote response = %q, want disabled confirmation", got)
	}
}

func TestCommandMenusIncludeHideQuote(t *testing.T) {
	for _, locale := range []Locale{LocaleIndonesian, LocaleEnglish} {
		found := false
		for _, command := range commandsForLocale(locale) {
			if command.Command == "hidequote" {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s command menu lacks /hidequote", locale)
		}
	}
}

var _ AccountQuota = (*hideQuoteAccountsFake)(nil)
var _ Messenger = (*hideQuoteMessengerFake)(nil)
