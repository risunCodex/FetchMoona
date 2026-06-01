package security

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// lookupHost is a package-level variable wrapping net.LookupHost so tests can override it.
var lookupHost = net.LookupHost

// blockedCIDRs defines IP ranges that should never be accessed.
var blockedCIDRStrings = []string{
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"127.0.0.0/8",
	"169.254.0.0/16",
	"100.64.0.0/10",
	"0.0.0.0/8",
	"::1/128",
	"fe80::/10",
	"fc00::/7",
}

var parsedCIDRs []*net.IPNet

func init() {
	for _, cidr := range blockedCIDRStrings {
		_, ipNet, err := net.ParseCIDR(cidr)
		if err != nil {
			panic(fmt.Sprintf("security: failed to parse CIDR %q: %v", cidr, err))
		}
		parsedCIDRs = append(parsedCIDRs, ipNet)
	}
}

// blockedHostSuffixes are domain suffixes that should never be accessed.
var blockedHostSuffixes = []string{".local", ".internal", ".lan"}

// blockedHostnames are exact hostnames that should never be accessed.
var blockedHostnames = []string{"localhost", "metadata.google.internal", "metadata.goog"}

// ValidateURL checks if a URL is safe to request (not SSRF).
// Returns nil if safe, error describing why it's blocked otherwise.
func ValidateURL(rawURL string) error {
	// 1. Parse URL
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("ssrf: invalid URL: %w", err)
	}

	// 2. Check scheme is http or https
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("ssrf: blocked scheme %q (only http/https allowed)", parsed.Scheme)
	}

	// 3. Check hostname is not blocked
	hostname := strings.ToLower(parsed.Hostname())
	if hostname == "" {
		return fmt.Errorf("ssrf: URL has no hostname, cannot validate target")
	}

	// Check exact blocked hostnames
	for _, blocked := range blockedHostnames {
		if hostname == blocked {
			return fmt.Errorf("ssrf: blocked hostname %q", hostname)
		}
	}

	// Check *.localhost
	if hostname == "localhost" || strings.HasSuffix(hostname, ".localhost") {
		return fmt.Errorf("ssrf: blocked hostname %q (localhost)", hostname)
	}

	// Check blocked suffixes
	for _, suffix := range blockedHostSuffixes {
		if strings.HasSuffix(hostname, suffix) {
			return fmt.Errorf("ssrf: blocked hostname %q (suffix %s)", hostname, suffix)
		}
	}

	// 4. Check if hostname is an IP literal
	if ip := net.ParseIP(hostname); ip != nil {
		if isPrivateIP(ip) {
			return fmt.Errorf("ssrf: blocked IP literal %s", hostname)
		}
	}

	// 5. Resolve hostname to IPs, check each resolved IP
	ips, err := lookupHost(hostname)
	if err != nil {
		return fmt.Errorf("ssrf: DNS resolution failed for %q: %w", hostname, err)
	}

	for _, ipStr := range ips {
		ip := net.ParseIP(ipStr)
		if ip == nil {
			continue
		}
		if isPrivateIP(ip) {
			return fmt.Errorf("ssrf: hostname %q resolves to blocked IP %s", hostname, ipStr)
		}
	}

	// 6. Check for metadata IP (169.254.169.254)
	// Already covered by 169.254.0.0/16 CIDR, but explicit check for clarity
	// is handled in isPrivateIP.

	return nil
}

// isPrivateIP checks if an IP is in a blocked range.
func isPrivateIP(ip net.IP) bool {
	for _, cidr := range parsedCIDRs {
		if cidr.Contains(ip) {
			return true
		}
	}
	return false
}

// CheckDialAddr validates a dial address (host:port) at connection time.
//
// It is intended for use as a net.Dialer.Control hook to mitigate DNS-rebinding
// SSRF (TOCTOU): ValidateURL resolves DNS once up front, but the actual
// connection performs its own resolution later. This re-checks the concrete IP
// that is about to be dialed against the blocked ranges, so a hostname that
// resolved to a public IP during validation but to a private/metadata IP at
// connect time is still blocked. It also catches octal/hex/decimal IP literals
// that only normalize to a private address at resolution time.
func CheckDialAddr(network, address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("ssrf: dial address %q is not a literal IP", address)
	}
	if isPrivateIP(ip) {
		return fmt.Errorf("ssrf: blocked dial to private/blocked IP %s", host)
	}
	return nil
}
