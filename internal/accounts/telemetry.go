package accounts

import (
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"net/url"
	"strings"
)

var sensitiveMetadataFragments = []string{
	"authorization", "cookie", "credential", "hmac", "nonce", "opaque", "link", "password", "secret", "signature", "token", "url", "uri", "api",
}

// RedactMetadata returns a recursive copy without values which could contain
// credentials, internal HMAC material, or full source/CDN URLs.
func RedactMetadata(metadata map[string]any) map[string]any {
	if metadata == nil {
		return nil
	}
	result := make(map[string]any, len(metadata))
	for k, v := range metadata {
		if sensitiveMetadataKey(k) {
			continue
		}
		redacted, ok := redactMetadataValue(v)
		if ok {
			result[k] = redacted
		}
	}
	return result
}

func sensitiveMetadataKey(key string) bool {
	key = strings.ToLower(key)
	for _, fragment := range sensitiveMetadataFragments {
		if strings.Contains(key, fragment) {
			return true
		}
	}
	return false
}

func redactMetadataValue(value any) (any, bool) {
	switch val := value.(type) {
	case string:
		if looksLikeURL(val) || looksLikeSensitiveValue(val) {
			return nil, false
		}
		return val, true
	case map[string]any:
		return RedactMetadata(val), true
	case []any:
		result := make([]any, 0, len(val))
		for _, item := range val {
			if r, ok := redactMetadataValue(item); ok {
				result = append(result, r)
			}
		}
		return result, len(result) > 0
	default:
		return val, true
	}
}

// RedactAuditReason preserves ordinary operator context while removing any
// free-form value that resembles a credential, authorization value, or URL.
func RedactAuditReason(reason string) string {
	if reason == "" {
		return ""
	}
	if looksLikeURL(reason) || looksLikeSensitiveValue(reason) {
		return "[redacted]"
	}
	return reason
}

func looksLikeURL(value string) bool {
	return strings.Contains(value, "://") || strings.HasPrefix(value, "/")
}

func looksLikeSensitiveValue(value string) bool {
	if len(value) >= 32 {
		_, err := netip.ParseAddr(value)
		if err == nil {
			return true
		}
		if containsRawAPIKey(value) || containsLinkCode(value) {
			return true
		}
	}
	if len(value) > 0 && containsSensitiveLabel(value) {
		return true
	}
	return strings.ContainsAny(value, ".:/\\")
}

func containsSensitiveLabel(value string) bool {
	lower := strings.ToLower(value)
	for _, word := range []string{"password", "secret", "token", "key", "api", "hmac"} {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

func containsBase64Secret(value string) bool {
	if len(value) >= 44 {
		hasEquals := strings.Contains(value, "=")
		if !hasEquals {
			return false
		}
		for _, c := range value {
			if !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/=", c) {
				return false
			}
		}
		return true
	}
	return false
}

func containsRawAPIKey(value string) bool {
	if len(value) == 64 {
		_, err := hex.DecodeString(value)
		return err == nil
	}
	return false
}

func containsLinkCode(value string) bool {
	return len(value) >= 3 && strings.Count(value, "-") >= 3
}

func redactTelemetryText(value string, maximum int) string {
	if len(value) > maximum {
		value = value[:maximum]
	}
	return value
}

func redactRoute(route string) string {
	if strings.Contains(route, "?") {
		route, _, _ = strings.Cut(route, "?")
	}
	if len(route) > 128 {
		route = route[:128]
	}
	return route
}

func hashTelemetryValue(value, pepper string) string {
	h := sha256.Sum256([]byte(value + pepper))
	return hex.EncodeToString(h[:])
}

func normalizeStoredUserAgentFamily(value string) string {
	if value == "" {
		return ""
	}
	return strings.ToLower(value)
}

func normalizeIPPrefix(value string) string {
	ip, err := netip.ParseAddr(value)
	if err != nil {
		return ""
	}
	if ip.Is4() {
		b := ip.As4()
		return netip.AddrFrom4([4]byte{b[0], b[1], b[2], 0}).String() + "/24"
	}
	if ip.Is6() {
		b := ip.As16()
		return netip.AddrFrom16([16]byte{b[0], b[1], b[2], b[3], b[4], b[5], b[6], 0, 0, 0, 0, 0, 0, 0, 0, 0}).String() + "/56"
	}
	return ""
}

func NormalizeTelemetry(address netip.Addr, userAgent, origin, fetchSite, pepper string) Telemetry {
	return Telemetry{
		IPPrefix:        normalizeIPPrefix(address.String()),
		UserAgentHash:   hashTelemetryValue(userAgent, pepper),
		UserAgentFamily: normalizeStoredUserAgentFamily(userAgent),
		Origin:          normalizeOrigin(origin),
		FetchSite:       normalizeFetchSite(fetchSite),
	}
}

func normalizeUserAgentFamily(userAgent string) string {
	userAgent = strings.ToLower(userAgent)
	if strings.Contains(userAgent, "chrome") {
		return "chrome"
	}
	if strings.Contains(userAgent, "firefox") {
		return "firefox"
	}
	if strings.Contains(userAgent, "safari") && !strings.Contains(userAgent, "chrome") {
		return "safari"
	}
	return strings.SplitN(userAgent, "/", 2)[0]
}

func normalizeOrigin(origin string) string {
	origin = strings.TrimSpace(origin)
	if origin == "" || strings.EqualFold(origin, "null") {
		return ""
	}
	// Strip path/query and canonicalize scheme+host+port only
	if u, err := url.Parse(origin); err == nil {
		u.Path = ""
		u.RawQuery = ""
		u.Fragment = ""
		u.User = nil
		return strings.ToLower(u.String())
	}
	return strings.ToLower(origin)
}

func normalizeFetchSite(fetchSite string) string {
	fetchSite = strings.TrimSpace(fetchSite)
	switch strings.ToLower(fetchSite) {
	case "", "none":
		return ""
	case "same-origin", "same-site", "cross-site":
		return fetchSite
	default:
		return ""
	}
}
