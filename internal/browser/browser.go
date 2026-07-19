package browser

import (
	"context"
	"fmt"
	fhttp "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
	"github.com/bogdanfinn/tls-client/profiles"
	"io"
	"log/slog"
	"math/rand"
	"net"
	"net/url"
	"strings"
	"syscall"
	"time"
	"unicode"
)

// Profile maps a human-readable name to a tls-client ClientProfile.
type Profile struct {
	Name    string
	Profile profiles.ClientProfile
	UA      string
	SecChUA string
}

var ChromeMacOS = Profile{
	Name:    "chrome_macos",
	Profile: profiles.Chrome_146,
	UA:      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36",
	SecChUA: `"Google Chrome";v="146", "Chromium";v="146", "Not_A Brand";v="24"`,
}

var FirefoxMacOS = Profile{
	Name:    "firefox_macos",
	Profile: profiles.Firefox_147,
	UA:      "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:147.0) Gecko/20100101 Firefox/147.0",
	SecChUA: "",
}

var ChromeWindows = Profile{
	Name:    "chrome_windows",
	Profile: profiles.Chrome_146,
	UA:      "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36",
	SecChUA: `"Google Chrome";v="146", "Chromium";v="146", "Not_A Brand";v="24"`,
}

// Profiles is the list of all available browser profiles.
var Profiles = []Profile{ChromeMacOS, FirefoxMacOS, ChromeWindows}

// RandomProfile returns a randomly selected browser profile.
func RandomProfile() Profile {
	return Profiles[rand.Intn(len(Profiles))]
}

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
	hostname, err := validateURLStructure(rawURL)
	if err != nil {
		return err
	}

	// Resolve hostname to IPs, check each resolved IP.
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

	return nil
}

// ValidateURLStructure applies scheme/host/IP-literal SSRF checks without DNS.
// Use this for already-trusted cached metadata; full ValidateURL remains the
// gate for newly submitted remote fetches.
func ValidateURLStructure(rawURL string) error {
	_, err := validateURLStructure(rawURL)
	return err
}

func validateURLStructure(rawURL string) (string, error) {
	// 1. Parse URL
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("ssrf: invalid URL: %w", err)
	}

	// 2. Check scheme is http or https
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("ssrf: blocked scheme %q (only http/https allowed)", parsed.Scheme)
	}

	// 3. Check hostname is not blocked
	hostname := strings.ToLower(parsed.Hostname())
	if hostname == "" {
		return "", fmt.Errorf("ssrf: URL has no hostname, cannot validate target")
	}

	// Check exact blocked hostnames
	for _, blocked := range blockedHostnames {
		if hostname == blocked {
			return "", fmt.Errorf("ssrf: blocked hostname %q", hostname)
		}
	}

	// Check *.localhost
	if hostname == "localhost" || strings.HasSuffix(hostname, ".localhost") {
		return "", fmt.Errorf("ssrf: blocked hostname %q (localhost)", hostname)
	}

	// Check blocked suffixes
	for _, suffix := range blockedHostSuffixes {
		if strings.HasSuffix(hostname, suffix) {
			return "", fmt.Errorf("ssrf: blocked hostname %q (suffix %s)", hostname, suffix)
		}
	}

	// 4. Check if hostname is an IP literal
	if ip := net.ParseIP(hostname); ip != nil {
		if isPrivateIP(ip) {
			return "", fmt.Errorf("ssrf: blocked IP literal %s", hostname)
		}
	}

	return hostname, nil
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

// maxRedirects is the maximum number of redirects to follow.
const maxRedirects = 10

// Response wraps the essential fields from an HTTP response.
// Callers don't need to import fhttp directly.
type Response struct {
	StatusCode int
	Header     ResponseHeader
	Body       io.ReadCloser
	FinalURL   string // URL after redirects
	Proto      string
}

// ResponseHeader wraps fhttp.Header with a familiar interface.
type ResponseHeader map[string][]string

func (h ResponseHeader) Get(key string) string {
	vals := h[fhttp.CanonicalHeaderKey(key)]
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

// Client is a fluent HTTP client with full browser TLS+HTTP/2 fingerprinting.
type Client struct {
	inner        tls_client.HttpClient
	profile      Profile
	logger       *slog.Logger
	allowPrivate bool
	timeout      int // seconds; 0 means use defaultTimeout
}

const (
	maxBodySize    = 10 << 20 // 10 MB max response body
	defaultTimeout = 30       // seconds
)

// ClientOption configures a Client.
type ClientOption func(*Client)

// WithLogger sets the logger for the client.
func WithLogger(l *slog.Logger) ClientOption {
	return func(c *Client) { c.logger = l }
}

// WithTimeout sets the overall request timeout.
func WithTimeout(d time.Duration) ClientOption {
	return func(c *Client) {
		c.timeout = int(d.Seconds())
	}
}

// WithProfile sets the browser fingerprint profile.
func WithProfile(p Profile) ClientOption {
	return func(c *Client) { c.profile = p }
}

// WithAllowPrivate permits requests to private/loopback addresses.
// This is intended for tests only and must not be used in production.
func WithAllowPrivate() ClientOption {
	return func(c *Client) { c.allowPrivate = true }
}

// NewClient creates a new HTTP client with full browser fingerprinting via tls-client.
// Returns nil if the underlying tls-client cannot be initialized (caller should handle).
func NewClient(opts ...ClientOption) *Client {
	c := &Client{
		profile: RandomProfile(),
		logger:  slog.Default(),
	}
	for _, opt := range opts {
		opt(c)
	}

	timeout := defaultTimeout
	if c.timeout > 0 {
		timeout = c.timeout
	}

	jar := tls_client.NewCookieJar()
	tlsOpts := []tls_client.HttpClientOption{
		tls_client.WithTimeoutSeconds(timeout),
		tls_client.WithClientProfile(c.profile.Profile),
		tls_client.WithCookieJar(jar),
		tls_client.WithNotFollowRedirects(),
	}
	// Unless private access is explicitly allowed (tests), install a dial-time
	// Control hook that re-validates the concrete IP being connected to. This
	// closes the DNS-rebinding TOCTOU gap between ValidateURL (which
	// resolves up front) and the actual connection (which resolves again).
	if !c.allowPrivate {
		tlsOpts = append(tlsOpts, tls_client.WithDialer(net.Dialer{
			Timeout: time.Duration(timeout) * time.Second,
			Control: func(network, address string, _ syscall.RawConn) error {
				return CheckDialAddr(network, address)
			},
		}))
	}

	inner, err := tls_client.NewHttpClient(tls_client.NewNoopLogger(), tlsOpts...)
	if err != nil {
		c.logger.Error("tls-client init failed, falling back to default profile", "error", err)
		fallbackOpts := []tls_client.HttpClientOption{
			tls_client.WithTimeoutSeconds(timeout),
			tls_client.WithCookieJar(jar),
			tls_client.WithNotFollowRedirects(),
		}
		if !c.allowPrivate {
			fallbackOpts = append(fallbackOpts, tls_client.WithDialer(net.Dialer{
				Timeout: time.Duration(timeout) * time.Second,
				Control: func(network, address string, _ syscall.RawConn) error {
					return CheckDialAddr(network, address)
				},
			}))
		}
		inner, err = tls_client.NewHttpClient(tls_client.NewNoopLogger(), fallbackOpts...)
		if err != nil {
			c.logger.Error("httpx: cannot create HTTP client", "error", err)
			return nil
		}
	}
	c.inner = inner
	return c
}

// Request is a fluent builder for HTTP requests.
type Request struct {
	client  *Client
	method  string
	url     string
	headers map[string]string
	cookies string
	body    io.Reader
}

// Get creates a GET request builder.
func (c *Client) Get(url string) *Request {
	return &Request{client: c, method: fhttp.MethodGet, url: url, headers: make(map[string]string)}
}

// Post creates a POST request builder.
func (c *Client) Post(url string) *Request {
	return &Request{client: c, method: fhttp.MethodPost, url: url, headers: make(map[string]string)}
}

// Header sets a custom header on the request.
func (r *Request) Header(key, value string) *Request {
	r.headers[key] = value
	return r
}

// Cookie sets the raw Cookie header string.
func (r *Request) Cookie(raw string) *Request {
	r.cookies = raw
	return r
}

// Referer sets the Referer header.
func (r *Request) Referer(ref string) *Request {
	r.headers["Referer"] = ref
	return r
}

// Body sets the request body.
func (r *Request) Body(body io.Reader) *Request {
	r.body = body
	return r
}

// ContentType sets the Content-Type header.
func (r *Request) ContentType(ct string) *Request {
	r.headers["Content-Type"] = ct
	return r
}

// Send executes the request with SSRF validation, browser-like headers, and safe redirect following.
func (r *Request) Send(ctx context.Context) (*Response, error) {
	// SSRF validation
	if !r.client.allowPrivate {
		if err := ValidateURL(r.url); err != nil {
			return nil, fmt.Errorf("ssrf check: %w", err)
		}
	}

	currentURL := r.url
	for hops := 0; ; hops++ {
		req, err := fhttp.NewRequestWithContext(ctx, r.method, currentURL, r.body)
		if err != nil {
			return nil, fmt.Errorf("create request: %w", err)
		}

		// Browser-like default headers with ordering.
		p := r.client.profile
		ordered := []string{"accept", "accept-language", "user-agent"}
		req.Header = fhttp.Header{
			"accept":          {"text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8"},
			"accept-language": {"en-US,en;q=0.9"},
			"user-agent":      {p.UA},
		}
		if p.SecChUA != "" {
			req.Header.Set("sec-ch-ua", p.SecChUA)
			req.Header.Set("sec-ch-ua-mobile", "?0")
			req.Header.Set("sec-ch-ua-platform", `"Windows"`)
			ordered = append(ordered, "sec-ch-ua", "sec-ch-ua-mobile", "sec-ch-ua-platform")
		}

		// Apply custom headers (may override defaults).
		for k, v := range r.headers {
			req.Header.Set(k, v)
			ordered = append(ordered, strings.ToLower(k))
		}
		if r.cookies != "" {
			req.Header.Set("cookie", r.cookies)
			ordered = append(ordered, "cookie")
		}
		req.Header[fhttp.HeaderOrderKey] = ordered

		// Execute
		start := time.Now()
		resp, err := r.client.inner.Do(req)
		elapsed := time.Since(start)

		if err != nil {
			r.client.logger.Warn("http request failed",
				slog.String("method", r.method),
				slog.String("host", hostFromURL(currentURL)),
				slog.Duration("duration", elapsed),
				slog.String("error", err.Error()),
			)
			return nil, err
		}

		// Check for redirect (3xx with Location header)
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			if hops >= maxRedirects {
				resp.Body.Close()
				return nil, fmt.Errorf("httpx: too many redirects (max %d)", maxRedirects)
			}

			location := resp.Header.Get("Location")
			if location == "" {
				// No Location header — treat as final response
				return buildResponse(resp, currentURL), nil
			}

			// Resolve relative redirect URLs
			redirectURL, err := resolveRedirect(currentURL, location)
			if err != nil {
				resp.Body.Close()
				return nil, fmt.Errorf("httpx: invalid redirect URL %q: %w", location, err)
			}

			// Validate redirect target for SSRF
			if !r.client.allowPrivate {
				if err := ValidateURL(redirectURL); err != nil {
					resp.Body.Close()
					return nil, fmt.Errorf("ssrf check on redirect: %w", err)
				}
			}

			// Drain and close the redirect response body
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()

			currentURL = redirectURL
			// POST redirects become GET (303, or 301/302 in practice)
			if resp.StatusCode == 303 || ((resp.StatusCode == 301 || resp.StatusCode == 302) && r.method == fhttp.MethodPost) {
				r.method = fhttp.MethodGet
				r.body = nil
			}
			continue
		}

		return buildResponse(resp, currentURL), nil
	}
}

// buildResponse wraps an fhttp.Response into our Response type.
func buildResponse(resp *fhttp.Response, requestURL string) *Response {
	finalURL := requestURL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	return &Response{
		StatusCode: resp.StatusCode,
		Header:     ResponseHeader(resp.Header),
		Body:       resp.Body,
		FinalURL:   finalURL,
		Proto:      resp.Proto,
	}
}

// resolveRedirect resolves a possibly-relative Location header against the current URL.
func resolveRedirect(currentURL, location string) (string, error) {
	base, err := url.Parse(currentURL)
	if err != nil {
		return "", err
	}
	ref, err := url.Parse(location)
	if err != nil {
		return "", err
	}
	return base.ResolveReference(ref).String(), nil
}

// FetchHTML sends GET, reads body as string, returns (body, finalURL, error).
func (r *Request) FetchHTML(ctx context.Context) (string, string, error) {
	resp, err := r.Send(ctx)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize))
	if err != nil {
		return "", "", fmt.Errorf("read body: %w", err)
	}
	return string(body), resp.FinalURL, nil
}

// FetchJSON sends the request and reads the body as a string for regex parsing.
func (r *Request) FetchJSON(ctx context.Context) (string, error) {
	resp, err := r.Send(ctx)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize))
	if err != nil {
		return "", fmt.Errorf("read body: %w", err)
	}
	return string(body), nil
}

// hostFromURL extracts just the hostname from a URL for compact logging.
func hostFromURL(rawURL string) string {
	// Fast path: find :// then next /
	start := strings.Index(rawURL, "://")
	if start < 0 {
		return rawURL
	}
	start += 3
	end := strings.IndexByte(rawURL[start:], '/')
	if end < 0 {
		return rawURL[start:]
	}
	return rawURL[start : start+end]
}
