package platform

import (
	"context"

	"fetchmoona/internal/extract"
)

// GuardedExtractor wraps an extract.Extractor with circuit breaker protection.
// If the breaker is open, Extract returns immediately without calling the
// underlying extractor.
type GuardedExtractor struct {
	inner    extract.Extractor
	breaker  *CircuitBreaker
	platform string
}

// NewGuardedExtractor wraps an extractor with circuit breaker logic from the
// given registry.
func NewGuardedExtractor(inner extract.Extractor, registry *BreakerRegistry, platform string) *GuardedExtractor {
	return &GuardedExtractor{
		inner:    inner,
		breaker:  registry.Get(platform),
		platform: platform,
	}
}

// Match delegates to the inner extractor.
func (g *GuardedExtractor) Match(rawURL string) bool {
	return g.inner.Match(rawURL)
}

// Extract checks the circuit breaker before delegating to the inner extractor.
// On upstream/network failures the breaker records a failure; on success it
// records success. Validation and auth errors do not affect the breaker.
func (g *GuardedExtractor) Extract(ctx context.Context, rawURL string, opts extract.ExtractOptions) (*extract.Result, error) {
	if !g.breaker.Allow() {
		return nil, NewCircuitOpenError(g.platform, g.breaker.cooldown)
	}

	result, err := g.inner.Extract(ctx, rawURL, opts)
	if err != nil {
		if IsCircuitBreakerFailure(err) {
			g.breaker.RecordFailure()
		}
		return nil, err
	}

	g.breaker.RecordSuccess()
	return result, nil
}
