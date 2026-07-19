package telegram

import "testing"

func TestFormatTelegramMessageQuotesAndEscapesText(t *testing.T) {
	input := "Description:\n\n**Important & safe** <script> /sd <URL>"
	want := "<blockquote>Description:\n\n<b>Important &amp; safe</b> &lt;script&gt; /sd &lt;URL&gt;</blockquote>"
	if got := formatTelegramMessage(input); got != want {
		t.Fatalf("formatTelegramMessage() = %q, want %q", got, want)
	}
}

func TestFormatTelegramMessageOnlyFormatsCompleteNonEmptyBoldPairs(t *testing.T) {
	tests := map[string]string{
		"plain":                 "<blockquote>plain</blockquote>",
		"**bold**":              "<blockquote><b>bold</b></blockquote>",
		"before **bold** after": "<blockquote>before <b>bold</b> after</blockquote>",
		"unclosed **bold":       "<blockquote>unclosed **bold</blockquote>",
		"empty **** marker":     "<blockquote>empty **** marker</blockquote>",
		"**one** and **two**":   "<blockquote><b>one</b> and <b>two</b></blockquote>",
		"already <b>unsafe</b>": "<blockquote>already &lt;b&gt;unsafe&lt;/b&gt;</blockquote>",
		"":                      "",
	}
	for input, want := range tests {
		t.Run(input, func(t *testing.T) {
			if got := formatTelegramMessage(input); got != want {
				t.Errorf("formatTelegramMessage(%q) = %q, want %q", input, got, want)
			}
		})
	}
}
