package cookie

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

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
