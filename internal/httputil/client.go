package httputil

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// ClientIP extracts the client IP from an HTTP request using a trust
// order of X-Forwarded-For, X-Real-IP, then RemoteAddr. Header values
// are validated with net.ParseIP; invalid entries are skipped.
func ClientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); forwarded != "" {
		parts := strings.Split(forwarded, ",")
		if len(parts) > 0 {
			candidate := strings.TrimSpace(parts[0])
			if net.ParseIP(candidate) != nil {
				return candidate
			}
		}
	}
	if realIP := strings.TrimSpace(r.Header.Get("X-Real-IP")); realIP != "" {
		if net.ParseIP(realIP) != nil {
			return realIP
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func HostFromURL(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(parsed.Hostname()))
}

func SameHost(a, b string) bool {
	hostA := HostFromURL(a)
	hostB := HostFromURL(b)
	return hostA != "" && hostB != "" && hostA == hostB
}

func CookieForSameHost(cookieHeader, urlA, urlB string) string {
	if strings.TrimSpace(cookieHeader) == "" {
		return ""
	}
	if !SameHost(urlA, urlB) {
		return ""
	}
	return cookieHeader
}
