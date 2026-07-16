package browser

import (
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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

// HealthStats tracks cookie account health
type HealthStats struct {
	Successes int64     `json:"successes"`
	Failures  int64     `json:"failures"`
	LastFail  time.Time `json:"last_fail,omitempty"`
}

// Account represents a stored cookie set for a domain
type Account struct {
	ID        string      `json:"id"`
	Domain    string      `json:"domain"`
	Cookies   []Cookie    `json:"cookies"`
	RawHeader string      `json:"raw_header"`
	Health    HealthStats `json:"health"`
	LastUsed  time.Time   `json:"last_used"`
	CreatedAt time.Time   `json:"created_at"`
}

// Pool manages multiple cookie accounts per domain with LRU selection
type Pool struct {
	mu       sync.RWMutex
	accounts map[string]*Account // keyed by ID
	domains  map[string][]string // domain -> list of account IDs
}

// NewPool creates an empty cookie pool
func NewPool() *Pool {
	return &Pool{
		accounts: make(map[string]*Account),
		domains:  make(map[string][]string),
	}
}

// Add parses and stores cookies, returns the account ID
func (p *Pool) Add(domain string, raw string) (string, error) {
	cookies, err := Parse(raw)
	if err != nil {
		return "", fmt.Errorf("failed to parse cookies: %w", err)
	}

	id := uuid.New().String()
	account := &Account{
		ID:        id,
		Domain:    domain,
		Cookies:   cookies,
		RawHeader: ToRawHeader(cookies),
		CreatedAt: time.Now(),
		LastUsed:  time.Now(),
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	p.accounts[id] = account
	p.domains[domain] = append(p.domains[domain], id)

	return id, nil
}

// Get returns the healthiest, least-recently-used cookie account for a domain.
// Returns a copy — safe to use without holding the pool lock.
func (p *Pool) Get(domain string) (*Account, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	ids, ok := p.domains[domain]
	if !ok || len(ids) == 0 {
		return nil, false
	}

	// Find the best account: lowest failure rate, then LRU
	var best *Account
	for _, id := range ids {
		acc := p.accounts[id]
		if acc == nil {
			continue
		}
		if best == nil || betterAccount(acc, best) {
			best = acc
		}
	}

	if best == nil {
		return nil, false
	}

	best.LastUsed = time.Now()
	// Return a copy to avoid data races with concurrent pool operations.
	cp := *best
	return &cp, true
}

// betterAccount returns true if a is a better choice than b
func betterAccount(a, b *Account) bool {
	// Prefer fewer failures
	aRate := failureRate(a)
	bRate := failureRate(b)
	if aRate != bRate {
		return aRate < bRate
	}
	// If same rate, prefer LRU (older LastUsed)
	return a.LastUsed.Before(b.LastUsed)
}

func failureRate(a *Account) float64 {
	total := a.Health.Successes + a.Health.Failures
	if total == 0 {
		return 0
	}
	return float64(a.Health.Failures) / float64(total)
}

// RecordSuccess marks a successful use of an account
func (p *Pool) RecordSuccess(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if acc, ok := p.accounts[id]; ok {
		atomic.AddInt64(&acc.Health.Successes, 1)
	}
}

// RecordFailure marks a failed use of an account
func (p *Pool) RecordFailure(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if acc, ok := p.accounts[id]; ok {
		atomic.AddInt64(&acc.Health.Failures, 1)
		acc.Health.LastFail = time.Now()
	}
}

// Remove deletes an account from the pool
func (p *Pool) Remove(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	acc, ok := p.accounts[id]
	if !ok {
		return false
	}

	delete(p.accounts, id)

	// Remove from domain index
	domain := acc.Domain
	ids := p.domains[domain]
	for i, aid := range ids {
		if aid == id {
			p.domains[domain] = append(ids[:i], ids[i+1:]...)
			break
		}
	}
	if len(p.domains[domain]) == 0 {
		delete(p.domains, domain)
	}

	return true
}

// List returns all accounts (for API listing).
// Returns deep copies to prevent mutation of pool internals.
func (p *Pool) List() []Account {
	p.mu.RLock()
	defer p.mu.RUnlock()

	result := make([]Account, 0, len(p.accounts))
	for _, acc := range p.accounts {
		cp := *acc
		cp.Cookies = make([]Cookie, len(acc.Cookies))
		copy(cp.Cookies, acc.Cookies)
		result = append(result, cp)
	}
	return result
}

// GetByID returns a specific account by ID (returns a copy for safety).
func (p *Pool) GetByID(id string) (*Account, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	acc, ok := p.accounts[id]
	if !ok {
		return nil, false
	}
	cp := *acc
	return &cp, true
}
