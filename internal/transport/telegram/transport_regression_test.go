package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fetchmoona/internal/accounts"
	"fetchmoona/internal/downloader"

	"github.com/redis/go-redis/v9"
)

type quotaExceededGuestStore struct {
	quota Quota
}

type commandSyncCall struct {
	admin        bool
	userID       int64
	languageCode string
	commands     []BotCommand
}

type commandSyncFake struct {
	calls []commandSyncCall
	fail  map[string]error
}

func (f *commandSyncFake) SetCommands(_ context.Context, languageCode string, commands []BotCommand) error {
	f.calls = append(f.calls, commandSyncCall{languageCode: languageCode, commands: append([]BotCommand(nil), commands...)})
	return f.fail["public:"+languageCode]
}

func (f *commandSyncFake) SetUserCommands(_ context.Context, userID int64, languageCode string, commands []BotCommand) error {
	f.calls = append(f.calls, commandSyncCall{admin: true, userID: userID, languageCode: languageCode, commands: append([]BotCommand(nil), commands...)})
	return f.fail["admin:"+languageCode]
}

func (*commandSyncFake) SetWebhook(context.Context, string, string) error { return nil }
func (*commandSyncFake) DeleteWebhook(context.Context) error              { return nil }
func (*commandSyncFake) GetUpdates(context.Context, int64, int) ([]Update, error) {
	return nil, nil
}
func (*commandSyncFake) SendMessage(context.Context, int64, string) error { return nil }
func (*commandSyncFake) SendMessageID(context.Context, int64, string) (int64, error) {
	return 0, nil
}
func (*commandSyncFake) EditMessage(context.Context, int64, int64, string) error { return nil }
func (*commandSyncFake) DeleteMessage(context.Context, int64, int64) error       { return nil }
func (*commandSyncFake) SendChatAction(context.Context, int64, string) error     { return nil }
func (*commandSyncFake) SendMedia(context.Context, int64, MediaUpload) error     { return nil }
func (*commandSyncFake) SendMediaAlbum(context.Context, int64, MediaAlbumUpload) error {
	return nil
}
func (*commandSyncFake) SendFallbackButton(context.Context, int64, string, string) error { return nil }
func (*commandSyncFake) SendMenuButtons(context.Context, int64, string, []CallbackButton) error {
	return nil
}
func (*commandSyncFake) SendQualityButtons(context.Context, int64, string, []CallbackButton, ...URLButton) error {
	return nil
}
func (*commandSyncFake) AnswerCallback(context.Context, string, string) error { return nil }

func TestRuntimeRunStopsOnShutdownContext(t *testing.T) {
	ready := &atomic.Bool{}
	runtime := &Runtime{
		config: Config{
			Environment:   EnvironmentProduction,
			WebhookURL:    "https://example.com/webhook",
			WebhookSecret: "secret",
		},
		api:   &commandSyncFake{},
		ready: ready,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runtime.Run(ctx) }()
	deadline := time.Now().Add(time.Second)
	for !ready.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !ready.Load() {
		t.Fatal("runtime did not become ready")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Telegram runtime did not terminate on shutdown")
	}
	if ready.Load() {
		t.Fatal("runtime remained ready after shutdown")
	}
}

type durableCallbackRecord struct {
	owner  int64
	action json.RawMessage
	state  string
}

type durableCallbackFake struct {
	records map[string]durableCallbackRecord
}

func (s *durableCallbackFake) IssueTelegramCallback(_ context.Context, token string, owner int64, action json.RawMessage, _ time.Time) error {
	if s.records == nil {
		s.records = make(map[string]durableCallbackRecord)
	}
	s.records[token] = durableCallbackRecord{owner: owner, action: append(json.RawMessage(nil), action...), state: "pending"}
	return nil
}

func (s *durableCallbackFake) ConsumeTelegramCallback(_ context.Context, token string, owner int64) (json.RawMessage, error) {
	record, ok := s.records[token]
	if !ok {
		return nil, accounts.ErrTelegramCallbackNotFound
	}
	if record.owner != owner {
		return nil, accounts.ErrTelegramCallbackOwner
	}
	if record.state == "processing" {
		return nil, accounts.ErrTelegramCallbackProcessing
	}
	record.state = "processing"
	s.records[token] = record
	return append(json.RawMessage(nil), record.action...), nil
}

func (s quotaExceededGuestStore) Reserve(context.Context, int64) (Quota, error) {
	return s.quota, ErrQuotaExceeded
}

func (s quotaExceededGuestStore) Status(context.Context, int64) (Quota, error) {
	return s.quota, nil
}

func TestReserveGuestPreservesResetAtOnQuotaExceeded(t *testing.T) {
	resetAt := time.Now().Add(5*time.Hour + 59*time.Minute)
	adapter, err := NewAccountQuotaAdapter(nil, quotaExceededGuestStore{quota: Quota{ResetAt: resetAt}})
	if err != nil {
		t.Fatalf("NewAccountQuotaAdapter() error = %v", err)
	}

	_, quota, err := adapter.ReserveLink(context.Background(), Actor{TelegramUserID: 42, ChatID: 42})
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("ReserveLink() error = %v, want ErrQuotaExceeded", err)
	}
	if quota.ResetAt.IsZero() {
		t.Fatal("ReserveLink() discarded ResetAt on quota exhaustion")
	}
	if got := formatCountdown(time.Until(quota.ResetAt)); got == "" || got == "-" {
		t.Fatalf("quota countdown = %q, want active reset countdown", got)
	}
}

func TestAdminTelegramIDBypassesOnlyTelegramQuota(t *testing.T) {
	adapter, err := NewAccountQuotaAdapter(nil, quotaExceededGuestStore{}, WithAdminTelegramIDs([]int64{5075765463}))
	if err != nil {
		t.Fatalf("NewAccountQuotaAdapter() error = %v", err)
	}
	account, quota, err := adapter.ReserveLink(context.Background(), Actor{TelegramUserID: 5075765463, ChatID: 5075765463})
	if err != nil || !account.Admin || account.Plan != "max" || quota.Remaining != -1 {
		t.Fatalf("admin ReserveLink() = %#v, %#v, %v; want unlimited admin access", account, quota, err)
	}
	if _, _, err := adapter.ReserveLink(context.Background(), Actor{TelegramUserID: 7, ChatID: 7}); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("non-admin ReserveLink() error = %v, want ErrQuotaExceeded", err)
	}
}

func TestSyncCommandMenuUpdatesLocalizedScopesIndependently(t *testing.T) {
	api := &commandSyncFake{fail: map[string]error{"public:": errors.New("default unavailable")}}
	runtime := &Runtime{config: Config{AdminUserIDs: []int64{5075765463}}, api: api}
	if err := runtime.SyncCommandMenu(context.Background()); err == nil {
		t.Fatal("SyncCommandMenu() error = nil, want reported default-scope failure")
	}
	if len(api.calls) != 6 {
		t.Fatalf("command sync calls = %#v, want default + Indonesian + English + three admin scopes", api.calls)
	}

	public := api.calls[:3]
	for index, languageCode := range []string{"", string(LocaleIndonesian), string(LocaleEnglish)} {
		if public[index].admin || public[index].languageCode != languageCode {
			t.Fatalf("public command call = %#v, want %q locale scope", public[index], languageCode)
		}
	}
	for _, command := range public[2].commands {
		if command.Command == "admin" {
			t.Fatalf("public English menu exposed admin command: %#v", public[2].commands)
		}
	}

	for index, languageCode := range []string{"", string(LocaleIndonesian), string(LocaleEnglish)} {
		call := api.calls[index+3]
		if !call.admin || call.userID != 5075765463 || call.languageCode != languageCode {
			t.Fatalf("admin command call = %#v, want %q localized chat-member scope", call, languageCode)
		}
		foundAdmin := false
		for _, command := range call.commands {
			if command.Command == "admin" {
				foundAdmin = true
			}
		}
		if !foundAdmin {
			t.Fatalf("admin menu lacks /admin: %#v", call.commands)
		}
	}
}

func TestAdminMenuIsNotPartOfPublicCommands(t *testing.T) {
	for _, locale := range []Locale{LocaleIndonesian, LocaleEnglish} {
		for _, command := range commandsForLocale(locale) {
			if command.Command == "admin" {
				t.Fatalf("public %s menu must not expose /admin", locale)
			}
		}
		found := false
		for _, command := range adminCommandsForLocale(locale) {
			if command.Command == "admin" {
				found = true
			}
		}
		if !found {
			t.Fatalf("admin %s menu must include /admin", locale)
		}
	}
}

func TestRedisProtocolURLCompatibility(t *testing.T) {
	valid := []string{
		"redis://default:password@127.0.0.1:6379/0",                      // Redis OSS / redis.io
		"rediss://default:password@redis.example.com:6380/0",             // Redis Cloud / managed TLS
		"rediss://default:password@global-sunfish-123.upstash.io:6379/0", // Upstash TCP TLS
	}
	for _, rawURL := range valid {
		t.Run(rawURL, func(t *testing.T) {
			if _, err := redis.ParseURL(rawURL); err != nil {
				t.Fatalf("redis.ParseURL(%q) error = %v", rawURL, err)
			}
		})
	}
	if _, err := redis.ParseURL("https://example.upstash.io"); err == nil {
		t.Fatal("Upstash REST HTTPS URL must not be accepted as a Redis protocol endpoint")
	}
}

func TestAutomaticSDQualityCandidatesPreferLowestSDFormat(t *testing.T) {
	candidates := automaticSDQualityCandidates([]downloader.MediaItem{
		{Quality: "1080p", Height: 1080, Width: 1920, FileSize: 20 << 20},
		{Quality: "480p", Height: 480, Width: 854, FileSize: 8 << 20},
		{Quality: "360p", Height: 360, Width: 640, FileSize: 5 << 20},
	})
	if len(candidates) != 1 || candidates[0].Quality != "360p" {
		t.Fatalf("/sd candidates = %#v, want lowest SD 360p", candidates)
	}
}

func TestPostgresCallbackStoreRetainsActionAndMarksReplayProcessing(t *testing.T) {
	persistence := &durableCallbackFake{}
	store, err := NewPostgresCallbackStore(persistence, time.Minute)
	if err != nil {
		t.Fatalf("NewPostgresCallbackStore() error = %v", err)
	}
	token, err := store.Issue(context.Background(), 42, CallbackAction{Mp3: &Mp3Action{URL: "https://facebook.example/video"}})
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	// Reconstructing the transport store simulates a bot process restart while
	// preserving the Postgres capability record.
	store, err = NewPostgresCallbackStore(persistence, time.Minute)
	if err != nil {
		t.Fatalf("NewPostgresCallbackStore() error = %v", err)
	}
	action, err := store.Consume(context.Background(), 42, token)
	if err != nil || action.Mp3 == nil || action.Mp3.URL != "https://facebook.example/video" {
		t.Fatalf("Consume() = %#v, %v; want durable MP3 action", action, err)
	}
	if _, err := store.Consume(context.Background(), 42, token); !errors.Is(err, ErrCallbackReplay) {
		t.Fatalf("replayed Consume() error = %v, want ErrCallbackReplay", err)
	}
	if _, err := store.Consume(context.Background(), 7, token); !errors.Is(err, ErrCallbackOwner) {
		t.Fatalf("other-owner Consume() error = %v, want ErrCallbackOwner", err)
	}
}

func TestMP3CallbackActionIssuesAndRendersForFacebookVideo(t *testing.T) {
	store, err := NewDevelopmentCallbackStore(EnvironmentDevelopment, time.Minute)
	if err != nil {
		t.Fatalf("NewDevelopmentCallbackStore() error = %v", err)
	}
	const owner = int64(42)
	const sourceURL = "https://www.facebook.com/reel/123"
	token, err := store.Issue(context.Background(), owner, CallbackAction{Mp3: &Mp3Action{URL: sourceURL}})
	if err != nil {
		t.Fatalf("Issue(MP3) error = %v", err)
	}
	action, err := store.Consume(context.Background(), owner, token)
	if err != nil || action.Mp3 == nil || action.Mp3.URL != sourceURL {
		t.Fatalf("Consume(MP3) = %#v, %v; want source action", action, err)
	}

	dispatcher := &CommandDispatcher{callbacks: store}
	rows := dispatcher.mediaKeyboard(context.Background(), Actor{TelegramUserID: owner, Locale: LocaleEnglish}, &downloader.Result{
		Platform:    "facebook",
		ContentType: "video",
		SourceURL:   sourceURL,
		Media: []downloader.MediaItem{
			{Quality: "hd", URL: "https://video.example/hd.mp4"},
			{Quality: "sd", URL: "https://video.example/sd.mp4"},
		},
	}, downloader.MediaItem{Quality: "hd", URL: "https://video.example/hd.mp4"})
	if len(rows) < 1 || len(rows[0]) != 1 || !strings.HasPrefix(rows[0][0].CallbackData, mp3CallbackPrefix) {
		t.Fatalf("Facebook video keyboard = %#v, want first MP3 callback row", rows)
	}
}

func TestMediaKeyboardOmitsMP3ForNonVideoContent(t *testing.T) {
	store, err := NewDevelopmentCallbackStore(EnvironmentDevelopment, time.Minute)
	if err != nil {
		t.Fatalf("NewDevelopmentCallbackStore() error = %v", err)
	}
	dispatcher := &CommandDispatcher{callbacks: store}
	cases := []struct {
		name        string
		contentType string
		item        downloader.MediaItem
	}{
		{name: "image", contentType: "image", item: downloader.MediaItem{Ext: "jpg", URL: "https://img.example/1.jpg"}},
		{name: "carousel", contentType: "carousel", item: downloader.MediaItem{Ext: "webp", URL: "https://img.example/1.webp"}},
		{name: "image-labeled-post", contentType: "post", item: downloader.MediaItem{Ext: "jpg", URL: "https://img.example/1.jpg"}},
		{name: "audio", contentType: "audio", item: downloader.MediaItem{Ext: "mp3", URL: "https://audio.example/1.mp3"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows := dispatcher.mediaKeyboard(context.Background(), Actor{TelegramUserID: 42, Locale: LocaleEnglish}, &downloader.Result{
				ContentType: tc.contentType,
				SourceURL:   "https://example.com/post",
			}, tc.item)
			for _, row := range rows {
				for _, button := range row {
					if strings.HasPrefix(button.CallbackData, mp3CallbackPrefix) {
						t.Fatalf("%s keyboard must not expose an MP3 callback: %#v", tc.name, rows)
					}
				}
			}
		})
	}
}

func TestMediaKeyboardShowsMP3ForVideoEvenWhenContentTypeIsPost(t *testing.T) {
	store, err := NewDevelopmentCallbackStore(EnvironmentDevelopment, time.Minute)
	if err != nil {
		t.Fatalf("NewDevelopmentCallbackStore() error = %v", err)
	}
	dispatcher := &CommandDispatcher{callbacks: store}
	rows := dispatcher.mediaKeyboard(context.Background(), Actor{TelegramUserID: 42, Locale: LocaleEnglish}, &downloader.Result{
		ContentType: "post",
		SourceURL:   "https://www.facebook.com/reel/1365347314980067/?rdid=abc&share_url=https%3A%2F%2Fwww.facebook.com%2Fshare%2Fr%2Fxyz%2F",
		Media:       []downloader.MediaItem{{Quality: "hd", URL: "https://video.example/hd.mp4", Ext: "mp4"}},
	}, downloader.MediaItem{Quality: "hd", URL: "https://video.example/hd.mp4", Ext: "mp4"})
	if len(rows) < 1 || len(rows[0]) != 1 || !strings.HasPrefix(rows[0][0].CallbackData, mp3CallbackPrefix) {
		t.Fatalf("video post keyboard = %#v, want MP3 callback row", rows)
	}
	if len(rows) < 2 || len(rows[1]) < 2 {
		t.Fatalf("keyboard = %#v, want origin row", rows)
	}
	origin := rows[1][len(rows[1])-1].URL
	if strings.Contains(origin, "share_url=") || strings.Contains(origin, "rdid=") {
		t.Fatalf("origin URL still has tracking nesting: %q", origin)
	}
	if origin != "https://www.facebook.com/reel/1365347314980067/" {
		t.Fatalf("origin URL = %q, want cleaned reel URL", origin)
	}
}

func TestGalleryResultsUseEveryMediaItem(t *testing.T) {
	gallery := &downloader.Result{ContentType: "carousel", Media: []downloader.MediaItem{{URL: "https://img.example/1.jpg", Ext: "jpg"}, {URL: "https://img.example/2.jpg", Ext: "jpg"}}}
	if !isGalleryResult(gallery) {
		t.Fatal("carousel with multiple images must use the media-group path")
	}
	imageGallery := &downloader.Result{ContentType: " IMAGE ", Media: []downloader.MediaItem{{URL: "https://img.example/1.jpg", Ext: "jpg"}, {URL: "https://img.example/2.jpg", Ext: "jpg"}}}
	if !isGalleryResult(imageGallery) {
		t.Fatal("image gallery must use the media-group path")
	}
	providerLabeledPost := &downloader.Result{ContentType: "post", Media: []downloader.MediaItem{{URL: "https://img.example/1.jpg", Ext: "jpg"}, {URL: "https://img.example/2.webp", Ext: "webp"}}}
	if !isGalleryResult(providerLabeledPost) {
		t.Fatal("multi-image post must use the media-group path even without carousel metadata")
	}
	unknownExtension := &downloader.Result{ContentType: "post", Media: []downloader.MediaItem{{URL: "https://img.example/1.jpg", Ext: "jpg"}, {URL: "https://img.example/2", Ext: ""}}}
	if isGalleryResult(unknownExtension) {
		t.Fatal("gallery classification must reject media without confirmed image type")
	}
	mixedVisualPost := &downloader.Result{ContentType: "post", Media: []downloader.MediaItem{{URL: "https://img.example/1.jpg", Ext: "jpg"}, {URL: "https://video.example/2.mp4", Ext: "mp4"}}}
	if isGalleryResult(mixedVisualPost) {
		t.Fatal("mixed image/video post must not use the image-gallery path")
	}
	videoPost := &downloader.Result{ContentType: "post", Media: []downloader.MediaItem{{URL: "https://video.example/1.mp4", Ext: "mp4"}, {URL: "https://video.example/2.mp4", Ext: "mp4"}}}
	if isGalleryResult(videoPost) {
		t.Fatal("multi-video post must not use the image-gallery path")
	}
}

func TestBuildReplyMarkupEmitsCallbackDataAndMediaGrid(t *testing.T) {
	markup := buildReplyMarkup([][]InlineButton{
		{{Text: "🎧 Convert to MP3", CallbackData: "mp3:token"}},
		{{Text: "𝗦𝗗", URL: "https://cdn.example/video.mp4"}, {Text: "Origin URL", URL: "https://source.example/post"}},
	}, nil, nil)
	if markup == nil || len(markup.InlineKeyboard) != 2 {
		t.Fatalf("markup rows = %#v, want 1 / 2-3 grid", markup)
	}
	if got := markup.InlineKeyboard[0][0].Data; got != "mp3:token" {
		t.Fatalf("callback_data = %q, want %q", got, "mp3:token")
	}
	if got := markup.InlineKeyboard[1][0].URL; got != "https://cdn.example/video.mp4" {
		t.Fatalf("quality URL = %q", got)
	}
	if got := markup.InlineKeyboard[1][1].URL; got != "https://source.example/post" {
		t.Fatalf("origin URL = %q", got)
	}

	payload, err := json.Marshal(markup)
	if err != nil {
		t.Fatalf("marshal reply markup: %v", err)
	}
	if got := string(payload); !strings.Contains(got, `"callback_data":"mp3:token"`) {
		t.Fatalf("serialized markup has no callback_data: %s", got)
	}
}
