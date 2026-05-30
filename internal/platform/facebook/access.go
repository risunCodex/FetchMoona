package facebook

import "strings"

// accessIssue classifies why a Facebook page can't be parsed without auth.
type accessIssue int

const (
	accessOK accessIssue = iota
	accessLoginRequired
	accessAgeGate
	accessSensitive
	accessUnavailable
)

// detectAccessIssue inspects page HTML for known access barriers.
func detectAccessIssue(body string) accessIssue {
	lower := strings.ToLower(body)

	// Content unavailable / removed.
	if strings.Contains(lower, "this content isn't available") ||
		strings.Contains(lower, "content isn't available right now") ||
		strings.Contains(lower, "this page isn't available") {
		return accessUnavailable
	}

	// Age restriction.
	if strings.Contains(lower, "age-restricted") ||
		strings.Contains(lower, "confirm your age") ||
		strings.Contains(lower, "you must be 18") {
		return accessAgeGate
	}

	// Sensitive content interstitial.
	if strings.Contains(lower, "sensitive content") ||
		strings.Contains(lower, "this photo may contain") ||
		strings.Contains(lower, "this video may show") {
		return accessSensitive
	}

	// Login wall: only treat as a barrier when there's no parseable media context.
	hasLoginWall := strings.Contains(lower, "you must log in to continue") ||
		strings.Contains(lower, "log in to facebook to start sharing") ||
		strings.Contains(lower, `"loginredirectreason"`)
	hasMedia := strings.Contains(body, "playable_url") ||
		strings.Contains(body, "browser_native_") ||
		strings.Contains(body, "image_uri") ||
		strings.Contains(body, "og:video")
	if hasLoginWall && !hasMedia {
		return accessLoginRequired
	}

	return accessOK
}

// isRetryableWithCookie reports whether a cookie retry is likely to help.
func (a accessIssue) isRetryableWithCookie() bool {
	switch a {
	case accessLoginRequired, accessAgeGate, accessSensitive:
		return true
	default:
		return false
	}
}
