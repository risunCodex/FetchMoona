package telegram

import (
	"strings"
	"testing"
	"time"
)

// TestLocalizedEveryUserFacingKeyHasDistinctLocales ensures both supported
// locales produce unique, non-empty text for every key shown to the user, so
// the bot never silently falls back to a single language.
func TestLocalizedEveryUserFacingKeyHasDistinctLocales(t *testing.T) {
	keys := []copyKey{
		copyStart,
		copyHelp,
		copyUnknown,
		copyLinkUsage,
		copyStatusUnavailable,
		copyQuotaExceeded,
		copyExtractFailed,
		copyNoFormats,
		copyDownloadFailed,
		copySendFileFailed,
		copyFileTooLarge,
		copyFallbackReady,
		copyCallbackInvalid,
		copyCallbackExpired,
		copyLinkSuccess,
		copyLinkInvalidCode,
		copyLinkExpired,
		copyLinkReplay,
		copyLinkConflict,
		copyLinkUnavailable,
		copyLinkAlready,
		copyUnlinkSuccess,
		copyUnlinkNotLinked,
		copyExtracting,
		copyChooseQuality,
		copyServerBusy,
		copyDownloading,
		copyDownloadComplete,
	}
	for _, key := range keys {
		id := localized(LocaleIndonesian, key)
		en := localized(LocaleEnglish, key)
		if id == "" {
			t.Errorf("Indonesian message empty for key %d", key)
		}
		if en == "" {
			t.Errorf("English message empty for key %d", key)
		}
		if id == en {
			t.Errorf("Indonesian and English identical for key %d: %q", key, id)
		}
	}
}

// TestFriendlyMessagesAreMultiLine guards the redesign requirement: the
// error/status/help messages users read for context must span multiple lines,
// while progress/labels/short callouts stay single-line on purpose.
func TestFriendlyMessagesAreMultiLine(t *testing.T) {
	friendlyKeys := []copyKey{
		copyStart,
		copyHelp,
		copyUnknown,
		copyLinkUsage,
		copyStatusUnavailable,
		copyQuotaExceeded,
		copyExtractFailed,
		copyNoFormats,
		copyDownloadFailed,
		copySendFileFailed,
		copyFileTooLarge,
		copyFallbackReady,
		copyCallbackInvalid,
		copyCallbackExpired,
		copyLinkSuccess,
		copyLinkInvalidCode,
		copyLinkExpired,
		copyLinkReplay,
		copyLinkConflict,
		copyLinkUnavailable,
		copyLinkAlready,
		copyUnlinkSuccess,
		copyUnlinkNotLinked,
		copyServerBusy,
	}
	for _, key := range friendlyKeys {
		id := localized(LocaleIndonesian, key)
		en := localized(LocaleEnglish, key)
		if !strings.Contains(id, "\n") {
			t.Errorf("Indonesian message key %d should be multi-line: %q", key, id)
		}
		if !strings.Contains(en, "\n") {
			t.Errorf("English message key %d should be multi-line: %q", key, en)
		}
	}
}

// TestProgressMessagesStaySingleLine guards the discipline that progress and
// label messages must NOT be multi-line — they live in chat status slots that
// flicker every few seconds and would feel noisy if padded.
func TestHelpUsesLiteralSDCommandSyntax(t *testing.T) {
	for _, locale := range []Locale{LocaleIndonesian, LocaleEnglish} {
		text := localized(locale, copyHelp)
		if !strings.Contains(text, "/sd <URL>") {
			t.Errorf("help locale %s must document literal /sd <URL>: %q", locale, text)
		}
		if strings.Contains(text, "&lt;") || strings.Contains(text, "&gt;") {
			t.Errorf("help locale %s must be plain text, not HTML-escaped: %q", locale, text)
		}
	}
}

func TestCallbackReplayUsesProcessingMessage(t *testing.T) {
	for _, locale := range []Locale{LocaleIndonesian, LocaleEnglish} {
		if got := localized(locale, copyProcessing); got == localized(locale, copyCallbackExpired) {
			t.Errorf("locale %s must distinguish callback replay from expired session", locale)
		}
	}
}

func TestProgressMessagesStaySingleLine(t *testing.T) {
	progressKeys := []copyKey{
		copyExtracting,
		copyExtractingSource,
		copyResolvingMedia,
		copyChooseQuality,
		copyDownloading,
		copyDownloadComplete,
		copyProcessing,
		copyMenuHelp,
		copyMenuStatus,
		copyOriginURL,
		copyOpenDownaria,
	}
	for _, key := range progressKeys {
		for _, locale := range []Locale{LocaleIndonesian, LocaleEnglish} {
			if msg := localized(locale, key); strings.Contains(msg, "\n") {
				t.Errorf("progress message key %d locale %s should stay single-line: %q", key, locale, msg)
			}
		}
	}
}

// TestLocalizedQuotaExceededMentionsLinkAndUpgrade guards the headline redesign:
// the quota-exceeded message must tell the user exactly how to recover — via
// /link or via Premium — in both languages.
func TestLocalizedQuotaExceededMentionsLinkAndUpgrade(t *testing.T) {
	id := localized(LocaleIndonesian, copyQuotaExceeded)
	en := localized(LocaleEnglish, copyQuotaExceeded)
	for _, snippet := range []string{"/link", "Premium"} {
		if !strings.Contains(id, snippet) {
			t.Errorf("Indonesian quota message missing %q: %q", snippet, id)
		}
		if !strings.Contains(en, snippet) {
			t.Errorf("English quota message missing %q: %q", snippet, en)
		}
	}
}

// TestStatusMessagesRespectLocale ensures the embedded quota status renderer
// switches language and keeps the full bilingual layout.
func TestStatusMessagesRespectLocale(t *testing.T) {
	reset := time.Date(2026, 7, 18, 14, 30, 0, 0, time.UTC)
	id := statusUnlinkedMessage(LocaleIndonesian, Quota{Remaining: 27, ResetAt: reset})
	en := statusUnlinkedMessage(LocaleEnglish, Quota{Remaining: 27, ResetAt: reset})
	if id == en {
		t.Fatalf("guest status message identical across locales: %q", id)
	}
	if !strings.Contains(id, "/link") {
		t.Errorf("guest status ID missing /link CTA: %q", id)
	}
	if !strings.Contains(en, "/link") {
		t.Errorf("guest status EN missing /link CTA: %q", en)
	}

	linked := statusLinkedMessage(LocaleIndonesian, "free", Quota{Remaining: 42, ResetAt: reset})
	if !strings.Contains(linked, "/unlink") {
		t.Errorf("linked status ID missing /unlink CTA: %q", linked)
	}
	linkedEN := statusLinkedMessage(LocaleEnglish, "free", Quota{Remaining: 42, ResetAt: reset})
	if !strings.Contains(linkedEN, "/unlink") {
		t.Errorf("linked status EN missing /unlink CTA: %q", linkedEN)
	}
	if linked == linkedEN {
		t.Fatalf("linked status identical across locales: %q", linked)
	}
}

// TestLocaleForDefaultsToIndonesianForIdCode verifies the resolver still maps
// "id" (and Indonesian-prefixed codes) to Indonesian without regressing.
func TestLocaleForDefaultsToIndonesianForIdCode(t *testing.T) {
	cases := map[string]Locale{
		"id":    LocaleIndonesian,
		"ID":    LocaleIndonesian,
		"id-ID": LocaleIndonesian,
		"en":    LocaleEnglish,
		"en-US": LocaleEnglish,
		"ru-RU": LocaleEnglish,
		"":      LocaleEnglish,
	}
	for input, want := range cases {
		if got := localeFor(input); got != want {
			t.Errorf("localeFor(%q) = %s, want %s", input, got, want)
		}
	}
}

// TestQuotaExceededMessageIncludesCountdown guards the requirement that the
// quota-exceeded reply shows a human-readable countdown to the next reset
// window in both locales, plus the /link and Premium CTAs.
func TestQuotaExceededMessageIncludesCountdown(t *testing.T) {
	reset := time.Now().Add(3*time.Hour + 45*time.Minute)
	id := quotaExceededMessage(LocaleIndonesian, reset)
	en := quotaExceededMessage(LocaleEnglish, reset)
	if id == en {
		t.Fatalf("quota-exceeded message identical across locales: %q", id)
	}
	for _, snippet := range []string{"/link", "Premium", "3h 45m"} {
		if !strings.Contains(id, snippet) {
			t.Errorf("ID quota message missing %q: %q", snippet, id)
		}
	}
	for _, snippet := range []string{"/link", "Premium", "3h 45m"} {
		if !strings.Contains(en, snippet) {
			t.Errorf("EN quota message missing %q: %q", snippet, en)
		}
	}
	if !strings.Contains(id, "reset dalam") {
		t.Errorf("ID message must use Indonesian phrasing for reset countdown: %q", id)
	}
	if !strings.Contains(en, "will reset in") {
		t.Errorf("EN message must use English phrasing for reset countdown: %q", en)
	}
}

// TestFormatCountdown exercises the helper that renders the countdown in the
// quota-exceeded reply, ensuring it picks the right unit shape.
func TestFormatCountdown(t *testing.T) {
	cases := map[time.Duration]string{
		0:                            "",
		-1 * time.Minute:             "",
		45 * time.Minute:             "45m",
		3*time.Hour + 45*time.Minute: "3h 45m",
		2 * time.Hour:                "2h",
		90 * time.Minute:             "1h 30m",
	}
	for d, want := range cases {
		if got := formatCountdown(d); got != want {
			t.Errorf("formatCountdown(%v) = %q, want %q", d, got, want)
		}
	}
}
