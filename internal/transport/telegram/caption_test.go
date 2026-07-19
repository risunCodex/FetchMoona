package telegram

import (
	"strings"
	"testing"

	"fetchmoona/internal/downloader"
)

// TestBuildMediaCaptionDropsAuthor guards the result-delivery contract: media
// captions must NOT include the user/profile name. The final result caption is
// a Telegram blockquote, and complete **bold** pairs render as bold HTML.
func TestBuildMediaCaptionDropsAuthor(t *testing.T) {
	cases := []struct {
		name     string
		result   *downloader.Result
		contains []string
		excludes []string
	}{
		{
			name: "instagram result uses blockquote and bold",
			result: &downloader.Result{
				Platform: "instagram",
				Author:   "@arianagrande",
				Title:    "Here is **the caption** that you want it",
			},
			contains: []string{"<blockquote>", "<b>the caption</b>", "</blockquote>"},
			excludes: []string{"@arianagrande", "Ariana", "<expandable_blockquote>"},
		},
		{
			name: "youtube result uses blockquote without author",
			result: &downloader.Result{
				Platform: "youtube",
				Author:   "ChannelName",
				Title:    "How to do X",
			},
			contains: []string{"<blockquote>How to do X</blockquote>"},
			excludes: []string{"ChannelName", "<expandable_blockquote>"},
		},
		{
			name:     "empty title returns empty caption",
			result:   &downloader.Result{Platform: "instagram", Author: "@x", Title: ""},
			contains: []string{},
			excludes: []string{"@x", "<b>", "<expandable_blockquote>"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := buildMediaCaption(tc.result, false)
			for _, want := range tc.contains {
				if !strings.Contains(out, want) {
					t.Errorf("caption missing %q: %q", want, out)
				}
			}
			for _, banned := range tc.excludes {
				if strings.Contains(out, banned) {
					t.Errorf("caption must not contain %q: %q", banned, out)
				}
			}
		})
	}
}

// TestLocalizedMp3Copy guards the new copy added for the MP3 callback flow.
func TestBuildMediaCaptionHonorsTelegramUTF16Limit(t *testing.T) {
	result := &downloader.Result{Platform: "instagram", Title: strings.Repeat("🙂", 1_000)}
	caption := buildMediaCaption(result, false)
	if !strings.HasPrefix(caption, "<blockquote>") || !strings.HasSuffix(caption, "</blockquote>") {
		t.Fatalf("caption lost result blockquote markup: %q", caption)
	}
	if strings.Count(caption, "🙂") != telegramCaptionTextLimit/2 {
		t.Fatalf("emoji count = %d, want %d", strings.Count(caption, "🙂"), telegramCaptionTextLimit/2)
	}
}

func TestBuildMediaCaptionCanBeHidden(t *testing.T) {
	result := &downloader.Result{Title: "**Hidden** title"}
	if got := buildMediaCaption(result, true); got != "" {
		t.Fatalf("buildMediaCaption(..., true) = %q, want empty caption", got)
	}
}

func TestLocalizedMp3Copy(t *testing.T) {
	keys := []copyKey{copyConverting, copyConvertFailed, copyMenuConvert, copyNoAudio, copyHideQuoteEnabled, copyHideQuoteDisabled}
	for _, key := range keys {
		id := localized(LocaleIndonesian, key)
		en := localized(LocaleEnglish, key)
		if id == "" || en == "" || id == en {
			t.Errorf("MP3 copy key %d missing or identical across locales: id=%q en=%q", key, id, en)
		}
	}
	if !strings.Contains(localized(LocaleIndonesian, copyMenuConvert), "MP3") {
		t.Errorf("Convert button label must mention MP3 in Indonesian")
	}
	if !strings.Contains(localized(LocaleEnglish, copyMenuConvert), "MP3") {
		t.Errorf("Convert button label must mention MP3 in English")
	}
}
