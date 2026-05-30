package security

import (
	"net/url"
	"strings"
	"unicode"
)

// sensitiveParams are query parameter names whose values should be redacted in logs.
var sensitiveParams = map[string]bool{
	"token":         true,
	"key":           true,
	"secret":        true,
	"password":      true,
	"access_token":  true,
	"api_key":       true,
	"auth":          true,
	"credential":    true,
	"client_secret": true,
	"private_key":   true,
}

// SanitizeText removes control characters (except newline, tab) from text.
func SanitizeText(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// RedactURL redacts sensitive query parameters from a URL for safe logging.
// Sensitive params have their values replaced with "[REDACTED]".
// If the URL cannot be parsed, it is returned as-is.
func RedactURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}

	query := parsed.Query()
	redacted := false

	for param := range query {
		if sensitiveParams[strings.ToLower(param)] {
			query.Set(param, "[REDACTED]")
			redacted = true
		}
	}

	if !redacted {
		return rawURL
	}

	parsed.RawQuery = query.Encode()
	return parsed.String()
}
