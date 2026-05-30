package cookie

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cookie represents a parsed HTTP cookie
type Cookie struct {
	Name     string     `json:"name"`
	Value    string     `json:"value"`
	Domain   string     `json:"domain"`
	Path     string     `json:"path"`
	Secure   bool       `json:"secure"`
	HttpOnly bool       `json:"httpOnly"`
	Expires  *time.Time `json:"expires,omitempty"`
}

// Parse auto-detects the cookie format and parses it
func Parse(input string) ([]Cookie, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return nil, fmt.Errorf("cookie: input string is empty, provide JSON array, Netscape format, or raw header")
	}

	// Try JSON first
	if strings.HasPrefix(input, "[") {
		return parseJSON(input)
	}

	// Try Netscape (lines with tabs)
	if looksLikeNetscape(input) {
		return parseNetscape(input)
	}

	// Fallback: raw header string
	return parseRawHeader(input)
}

func parseJSON(input string) ([]Cookie, error) {
	var cookies []Cookie
	if err := json.Unmarshal([]byte(input), &cookies); err != nil {
		return nil, fmt.Errorf("invalid JSON cookie format: %w", err)
	}
	return cookies, nil
}

func looksLikeNetscape(input string) bool {
	lines := strings.Split(input, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Netscape format has 7 tab-separated fields
		if len(strings.Split(line, "\t")) == 7 {
			return true
		}
		break
	}
	return false
}

func parseNetscape(input string) ([]Cookie, error) {
	var cookies []Cookie
	lines := strings.Split(input, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) != 7 {
			continue
		}
		c := Cookie{
			Domain:   parts[0],
			Path:     parts[2],
			Secure:   strings.ToUpper(parts[3]) == "TRUE",
			HttpOnly: strings.HasPrefix(parts[0], "#HttpOnly_"),
			Name:     parts[5],
			Value:    parts[6],
		}
		if c.HttpOnly {
			c.Domain = strings.TrimPrefix(c.Domain, "#HttpOnly_")
		}
		// Parse expiry timestamp
		if ts, err := strconv.ParseInt(parts[4], 10, 64); err == nil && ts > 0 {
			t := time.Unix(ts, 0)
			c.Expires = &t
		}
		cookies = append(cookies, c)
	}
	if len(cookies) == 0 {
		return nil, fmt.Errorf("cookie: no valid entries found in Netscape format input")
	}
	return cookies, nil
}

func parseRawHeader(input string) ([]Cookie, error) {
	var cookies []Cookie
	pairs := strings.Split(input, ";")
	for _, pair := range pairs {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		idx := strings.IndexByte(pair, '=')
		if idx < 0 {
			continue
		}
		cookies = append(cookies, Cookie{
			Name:  strings.TrimSpace(pair[:idx]),
			Value: strings.TrimSpace(pair[idx+1:]),
		})
	}
	if len(cookies) == 0 {
		return nil, fmt.Errorf("cookie: no valid name=value pairs found in raw header string")
	}
	return cookies, nil
}

// ToNetscape converts cookies to Netscape/Mozilla format string
func ToNetscape(cookies []Cookie) string {
	var sb strings.Builder
	sb.WriteString("# Netscape HTTP Cookie File\n")
	for _, c := range cookies {
		domain := c.Domain
		if c.HttpOnly {
			domain = "#HttpOnly_" + domain
		}
		httpOnly := "FALSE"
		if strings.HasPrefix(c.Domain, ".") {
			httpOnly = "TRUE"
		}
		secure := "FALSE"
		if c.Secure {
			secure = "TRUE"
		}
		expiry := "0"
		if c.Expires != nil {
			expiry = strconv.FormatInt(c.Expires.Unix(), 10)
		}
		path := c.Path
		if path == "" {
			path = "/"
		}
		fmt.Fprintf(&sb, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", domain, httpOnly, path, secure, expiry, c.Name, c.Value)
	}
	return sb.String()
}

// ToRawHeader converts cookies to a raw Cookie header string
func ToRawHeader(cookies []Cookie) string {
	var parts []string
	for _, c := range cookies {
		parts = append(parts, c.Name+"="+c.Value)
	}
	return strings.Join(parts, "; ")
}

// FilterByDomain returns cookies matching the given domain using RFC 6265 logic.
func FilterByDomain(cookies []Cookie, domain string) []Cookie {
	var result []Cookie
	for _, c := range cookies {
		if matchesDomain(c.Domain, domain) {
			result = append(result, c)
		}
	}
	return result
}

// matchesDomain implements RFC 6265 domain matching.
// A cookie domain matches a request domain if they are identical (case-insensitive)
// or if the request domain is a subdomain of the cookie domain.
func matchesDomain(cookieDomain, requestDomain string) bool {
	cookieDomain = strings.ToLower(strings.TrimPrefix(cookieDomain, "."))
	requestDomain = strings.ToLower(requestDomain)
	if cookieDomain == requestDomain {
		return true
	}
	return strings.HasSuffix(requestDomain, "."+cookieDomain)
}
