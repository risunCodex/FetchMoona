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
func (f *hideQuoteMessengerFake) SendMenuButtons(_ context.Context, _ int64, text string, _ []CallbackButton) error {
	f.messages = append(f.messages, text)
	return nil
}
func (*hideQuoteMessengerFake) SendQualityButtons(context.Context, int64, string, []CallbackButton, ...URLButton) error {
	return nil
}
func (*hideQuoteMessengerFake) AnswerCallback(context.Context, string, string) error { return nil }

func TestShowDescCommandOptsIntoVisibleCaptions(t *testing.T) {
	// Default is hidden captions.
	accounts := &hideQuoteAccountsFake{hideQuote: true}
	messenger := &hideQuoteMessengerFake{}
	dispatcher := &CommandDispatcher{accounts: accounts, messenger: messenger}
	update := Update{UpdateID: 1, Message: &Message{Chat: Chat{ID: 42}, From: &User{ID: 42, LanguageCode: "en"}, Text: "/showdesc"}}

	if err := dispatcher.DispatchTelegramUpdate(context.Background(), update); err != nil {
		t.Fatalf("first /showdesc error = %v", err)
	}
	if accounts.hideQuote || len(accounts.setTo) != 1 || accounts.setTo[0] {
		t.Fatalf("first /showdesc preference = %#v, want captions shown", accounts.setTo)
	}
	if len(messenger.messages) != 1 || messenger.messages[0] != localized(LocaleEnglish, copyHideQuoteDisabled) {
		t.Fatalf("first /showdesc response = %#v, want shown confirmation", messenger.messages)
	}

	if err := dispatcher.DispatchTelegramUpdate(context.Background(), update); err != nil {
		t.Fatalf("second /showdesc error = %v", err)
	}
	if !accounts.hideQuote || len(accounts.setTo) != 2 || !accounts.setTo[1] {
		t.Fatalf("second /showdesc preference = %#v, want captions hidden", accounts.setTo)
	}
	if got := messenger.messages[1]; got != localized(LocaleEnglish, copyHideQuoteEnabled) {
		t.Fatalf("second /showdesc response = %q, want hidden confirmation", got)
	}
}

func TestCommandMenusIncludeShowDesc(t *testing.T) {
	for _, locale := range []Locale{LocaleIndonesian, LocaleEnglish} {
		found := false
		for _, command := range commandsForLocale(locale) {
			if command.Command == "showdesc" {
				found = true
			}
			if command.Command == "hidequote" {
				t.Fatalf("%s command menu still exposes /hidequote", locale)
			}
		}
		if !found {
			t.Fatalf("%s command menu lacks /showdesc", locale)
		}
	}
}

func TestHideQuoteCommandIsRejected(t *testing.T) {
	accounts := &hideQuoteAccountsFake{hideQuote: true}
	messenger := &hideQuoteMessengerFake{}
	dispatcher := &CommandDispatcher{accounts: accounts, messenger: messenger}
	update := Update{UpdateID: 2, Message: &Message{Chat: Chat{ID: 42}, From: &User{ID: 42, LanguageCode: "en"}, Text: "/hidequote"}}
	if err := dispatcher.DispatchTelegramUpdate(context.Background(), update); err != nil {
		t.Fatalf("/hidequote error = %v", err)
	}
	if len(accounts.setTo) != 0 {
		t.Fatalf("/hidequote must not toggle preference: %#v", accounts.setTo)
	}
	if len(messenger.messages) != 1 || messenger.messages[0] != localized(LocaleEnglish, copyDefaultInvalid) {
		t.Fatalf("/hidequote response = %#v, want unknown-command menu reply", messenger.messages)
	}
}

func TestActorDefaultsToHiddenCaptions(t *testing.T) {
	actor := actorFrom(7, User{ID: 7, LanguageCode: "id"})
	if !actor.HideQuote {
		t.Fatal("actorFrom() must default HideQuote to true")
	}
}

func TestActorFromCapturesUsername(t *testing.T) {
	actor := actorFrom(9, User{ID: 9, Username: "sounta", LanguageCode: "en"})
	if actor.Username != "sounta" {
		t.Fatalf("Username = %q, want sounta", actor.Username)
	}
	if actor.TelegramUserID != 9 || actor.ChatID != 9 {
		t.Fatalf("ids = %d/%d, want 9/9", actor.TelegramUserID, actor.ChatID)
	}
}

var _ AccountQuota = (*hideQuoteAccountsFake)(nil)
var _ Messenger = (*hideQuoteMessengerFake)(nil)
