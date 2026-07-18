package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"fetchmoona/internal/downloader"

	"github.com/redis/go-redis/v9"
)

type quotaExceededGuestStore struct {
	quota Quota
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
