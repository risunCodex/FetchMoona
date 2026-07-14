package accounts

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/netip"
	"net/url"
	"strings"
)

var sensitiveMetadataFragments = []string{
	"authorization", "cookie", "credential", "hmac", "nonce", "password", "secret", "signature", "token", "url", "uri",
}

// RedactMetadata returns a recursive copy without values which could contain
// credentials, internal HMAC material, or full source/CDN URLs.
func RedactMetadata(metadata map[string]any) map[string]any {
	if len(metadata) == 0 {
		return map[string]any{}
	}
	redacted := make(map[string]any, len(metadata))
	for key, value := range metadata {
		if sensitiveMetadataKey(key) {
			continue
		}
		if safe, ok := redactMetadataValue(value); ok {
			redacted[key] = safe
		}
	}
	return redacted
}

func sensitiveMetadataKey(key string) bool {
	key = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(key), "-", "_"))
	if key == "api_key" || key == "apikey" || key == "key_hash" || key == "credential_hash" {
		return true
	}
	for _, fragment := range sensitiveMetadataFragments {
		if strings.Contains(key, fragment) {
			return true
		}
	}
	return false
}

func redactMetadataValue(value any) (any, bool) {
	switch typed := value.(type) {
	case nil, bool, float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return typed, true
	case string:
		if looksLikeURL(typed) || looksLikeSensitiveValue(typed) {
			return nil, false
		}
		return typed, true
	case []any:
		values := make([]any, 0, len(typed))
		for _, item := range typed {
			if safe, ok := redactMetadataValue(item); ok {
				values = append(values, safe)
			}
		}
		return values, true
	case map[string]any:
		return RedactMetadata(typed), true
	default:
		return nil, false
	}
}

// RedactAuditReason preserves ordinary operator context while removing any
// free-form value that resembles a credential, authorization value, or URL.
func RedactAuditReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ""
	}
	if looksLikeURL(reason) || looksLikeSensitiveValue(reason) {
		return "[redacted]"
	}
	return reason
}

func looksLikeURL(value string) bool {
	trimmed := strings.TrimSpace(value)
	decoded, _ := url.QueryUnescape(trimmed)
	parsed, err := url.Parse(trimmed)
	return strings.HasPrefix(trimmed, "//") || strings.HasPrefix(decoded, "//") ||
		(err == nil && parsed.IsAbs() && parsed.Host != "") || strings.Contains(trimmed, "://") || strings.Contains(decoded, "://")
}

func looksLikeSensitiveValue(value string) bool {
	value = strings.TrimSpace(value)
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "bearer ") || strings.HasPrefix(lower, "basic ") ||
		containsSensitiveLabel(lower) || containsBase64Secret(value) {
		return true
	}
	return containsRawAPIKey(value) || containsLinkCode(value)
}

func containsSensitiveLabel(value string) bool {
	for _, label := range []string{"authorization", "signature", "nonce", "hmac", "cookie", "token", "api_key", "apikey", "secret", "credential", "password"} {
		if strings.Contains(value, label+":") || strings.Contains(value, label+"=") || strings.Contains(value, "x-"+label) {
			return true
		}
	}
	return false
}

func containsBase64Secret(value string) bool {
	for _, candidate := range strings.FieldsFunc(value, func(r rune) bool {
		return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '+' || r == '/' || r == '_' || r == '-' || r == '=')
	}) {
		if len(candidate) < 40 {
			continue
		}
		if decoded, err := base64.StdEncoding.DecodeString(candidate); err == nil && len(decoded) >= 24 {
			return true
		}
		if decoded, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(candidate, "=")); err == nil && len(decoded) >= 24 {
			return true
		}
	}
	return false
}

func containsRawAPIKey(value string) bool {
	run := 0
	for _, character := range value {
		if (character >= '0' && character <= '9') || (character >= 'a' && character <= 'f') || (character >= 'A' && character <= 'F') {
			run++
			if run >= 64 {
				return true
			}
			continue
		}
		run = 0
	}
	return false
}

func containsLinkCode(value string) bool {
	upper := strings.ToUpper(value)
	for start := 0; start+38 <= len(upper); start++ {
		candidate := upper[start : start+38]
		if candidate[:3] != "DA-" || candidate[11] != '-' || candidate[20] != '-' || candidate[29] != '-' {
			continue
		}
		hexValue := strings.ReplaceAll(candidate[3:], "-", "")
		if len(hexValue) == 32 {
			if _, err := hex.DecodeString(hexValue); err == nil {
				return true
			}
		}
	}
	return false
}

func redactTelemetryText(value string, maximum int) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > maximum || looksLikeURL(value) || looksLikeSensitiveValue(value) {
		return ""
	}
	return value
}

func redactRoute(route string) string {
	route = strings.TrimSpace(route)
	if route == "" || len(route) > 512 || !strings.HasPrefix(route, "/") ||
		strings.ContainsAny(route, "?#") || strings.Contains(route[1:], "//") ||
		looksLikeURL(route) || looksLikeSensitiveValue(route) {
		return ""
	}
	return route
}

func hashTelemetryValue(value, pepper string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("accounts.user-agent-hash.v1\x00" + pepper + "\x00" + value))
	return hex.EncodeToString(sum[:])
}

func normalizeStoredUserAgentFamily(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "chromium", "curl", "edge", "firefox", "other", "safari":
		return strings.ToLower(strings.TrimSpace(value))
	default:
		return ""
	}
}

func normalizeIPPrefix(value string) string {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(value))
	if err != nil || (prefix.Addr().Is4() && prefix.Bits() != 24) || (prefix.Addr().Is6() && prefix.Bits() != 56) {
		return ""
	}
	return prefix.Masked().String()
}

func NormalizeTelemetry(address netip.Addr, userAgent, origin, fetchSite, pepper string) Telemetry {
	telemetry := Telemetry{
		UserAgentFamily: normalizeUserAgentFamily(userAgent),
		Origin:          normalizeOrigin(origin),
		FetchSite:       normalizeFetchSite(fetchSite),
	}
	if address.IsValid() {
		bits := 56
		if address.Is4() {
			bits = 24
		}
		telemetry.IPPrefix = netip.PrefixFrom(address, bits).Masked().String()
	}
	if userAgent != "" {
		sum := sha256.Sum256([]byte(pepper + "\x00" + userAgent))
		telemetry.UserAgentHash = hex.EncodeToString(sum[:])
	}
	return telemetry
}

func normalizeUserAgentFamily(userAgent string) string {
	ua := strings.ToLower(userAgent)
	switch {
	case strings.Contains(ua, "edg/"):
		return "edge"
	case strings.Contains(ua, "firefox/"):
		return "firefox"
	case strings.Contains(ua, "chrome/") || strings.Contains(ua, "chromium/"):
		return "chromium"
	case strings.Contains(ua, "safari/"):
		return "safari"
	case strings.Contains(ua, "curl/"):
		return "curl"
	case ua == "":
		return ""
	default:
		return "other"
	}
}

func normalizeOrigin(origin string) string {
	parsed, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.User != nil {
		return ""
	}
	return strings.ToLower(parsed.Scheme + "://" + parsed.Host)
}

func normalizeFetchSite(fetchSite string) string {
	site := strings.ToLower(strings.TrimSpace(fetchSite))
	switch site {
	case "same-origin", "same-site", "cross-site", "none":
		return site
	default:
		return ""
	}
}
