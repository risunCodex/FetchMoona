package telegram

import (
	"context"
	"testing"
)

type linkCodeAccountsFake struct {
	lastCode string
	calls    int
}

func (f *linkCodeAccountsFake) ResolveLocale(_ context.Context, actor Actor) (Locale, error) {
	return actor.Locale, nil
}
func (f *linkCodeAccountsFake) ResolveHideQuote(context.Context, Actor) (bool, error) {
	return true, nil
}
func (f *linkCodeAccountsFake) SetLocale(context.Context, Actor, Locale) error { return nil }
func (f *linkCodeAccountsFake) SetHideQuote(context.Context, Actor, bool) error {
	return nil
}
func (*linkCodeAccountsFake) ReserveLink(context.Context, Actor) (Account, Quota, error) {
	return Account{}, Quota{}, nil
}
func (*linkCodeAccountsFake) Status(context.Context, Actor) (Account, Quota, error) {
	return Account{}, Quota{}, nil
}
func (f *linkCodeAccountsFake) LinkIdentity(_ context.Context, _ Actor, code string) (Account, error) {
	f.calls++
	f.lastCode = code
	return Account{ID: "user-1", Plan: "free"}, nil
}
func (*linkCodeAccountsFake) UnlinkIdentity(context.Context, Actor) error { return nil }

type linkCodeMessengerFake struct{ messages []string }

func (f *linkCodeMessengerFake) SendMessage(_ context.Context, _ int64, text string) error {
	f.messages = append(f.messages, text)
	return nil
}
func (*linkCodeMessengerFake) SendMessageID(context.Context, int64, string) (int64, error) {
	return 0, nil
}
func (*linkCodeMessengerFake) EditMessage(context.Context, int64, int64, string) error { return nil }
func (*linkCodeMessengerFake) DeleteMessage(context.Context, int64, int64) error       { return nil }
func (*linkCodeMessengerFake) SendChatAction(context.Context, int64, string) error     { return nil }
func (*linkCodeMessengerFake) SendMedia(context.Context, int64, MediaUpload) error     { return nil }
func (*linkCodeMessengerFake) SendMediaAlbum(context.Context, int64, MediaAlbumUpload) error {
	return nil
}
func (*linkCodeMessengerFake) SendFallbackButton(context.Context, int64, string, string) error {
	return nil
}
func (f *linkCodeMessengerFake) SendMenuButtons(_ context.Context, _ int64, text string, _ []CallbackButton) error {
	f.messages = append(f.messages, text)
	return nil
}
func (*linkCodeMessengerFake) SendQualityButtons(context.Context, int64, string, []CallbackButton, ...URLButton) error {
	return nil
}
func (*linkCodeMessengerFake) AnswerCallback(context.Context, string, string) error { return nil }

func TestExtractLinkCodeAcceptsBareConsoleCode(t *testing.T) {
	code := "DA-5007FE7A-789A52F0-95A56DF5-6B16B1B6"
	if got := extractLinkCode("  " + code + "  "); got != code {
		t.Fatalf("extractLinkCode() = %q, want %q", got, code)
	}
	if got := extractLinkCode("not-a-code"); got != "" {
		t.Fatalf("extractLinkCode(random) = %q, want empty", got)
	}
	if got := extractLinkCode("/link " + code); got != "" {
		t.Fatalf("extractLinkCode(command) = %q, want empty (command path handles it)", got)
	}
}

func TestBareLinkCodeMessageLinksAccount(t *testing.T) {
	accounts := &linkCodeAccountsFake{}
	messenger := &linkCodeMessengerFake{}
	dispatcher := &CommandDispatcher{accounts: accounts, messenger: messenger}
	code := "da-5007fe7a-789a52f0-95a56df5-6b16b1b6"
	update := Update{
		UpdateID: 9,
		Message: &Message{
			Chat: Chat{ID: 42},
			From: &User{ID: 42, Username: "sounta", LanguageCode: "en"},
			Text: code,
		},
	}
	if err := dispatcher.DispatchTelegramUpdate(context.Background(), update); err != nil {
		t.Fatalf("DispatchTelegramUpdate() error = %v", err)
	}
	if accounts.calls != 1 {
		t.Fatalf("LinkIdentity calls = %d, want 1", accounts.calls)
	}
	if accounts.lastCode != "DA-5007FE7A-789A52F0-95A56DF5-6B16B1B6" {
		t.Fatalf("linked code = %q", accounts.lastCode)
	}
	if len(messenger.messages) != 1 || messenger.messages[0] != localized(LocaleEnglish, copyLinkSuccess) {
		t.Fatalf("messages = %#v, want link success", messenger.messages)
	}
}
