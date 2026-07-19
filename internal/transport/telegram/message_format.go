package telegram

import (
	"html"
	"strings"
)

// formatTelegramMessage turns a final extraction description into Telegram
// HTML. It quotes the whole description and translates complete **bold** pairs
// after escaping source text, so user-supplied titles cannot inject markup.
func formatTelegramMessage(text string) string {
	if text == "" {
		return ""
	}

	var out strings.Builder
	out.Grow(len(text) + len("<blockquote></blockquote>"))
	out.WriteString("<blockquote>")
	for {
		start := strings.Index(text, "**")
		if start < 0 {
			out.WriteString(html.EscapeString(text))
			break
		}
		out.WriteString(html.EscapeString(text[:start]))
		text = text[start+2:]

		end := strings.Index(text, "**")
		if end <= 0 {
			out.WriteString("**")
			out.WriteString(html.EscapeString(text))
			break
		}
		out.WriteString("<b>")
		out.WriteString(html.EscapeString(text[:end]))
		out.WriteString("</b>")
		text = text[end+2:]
	}
	out.WriteString("</blockquote>")
	return out.String()
}
