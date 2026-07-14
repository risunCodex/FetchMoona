package extract

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Registry holds all registered extractors and dispatches URLs
type Registry struct {
	extractors []Extractor
	timeout    time.Duration
}

// NewRegistry creates a registry with the given extractors and default timeout
func NewRegistry(timeout time.Duration, extractors ...Extractor) *Registry {
	return &Registry{
		extractors: extractors,
		timeout:    timeout,
	}
}

// Len returns the number of registered extractors.
func (r *Registry) Len() int {
	return len(r.extractors)
}

// Detect finds the first extractor that can handle the URL
func (r *Registry) Detect(url string) (Extractor, bool) {
	for _, ext := range r.extractors {
		if ext.CanHandle(url) {
			return ext, true
		}
	}
	return nil, false
}

// Extract detects the platform and runs extraction with timeout
func (r *Registry) Extract(ctx context.Context, url string) (*Result, error) {
	ext, ok := r.Detect(url)
	if !ok {
		return nil, Unsupported(url)
	}

	// Apply timeout
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	resultCh := make(chan *Result, 1)
	errCh := make(chan error, 1)

	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				errCh <- fmt.Errorf("extract: %s extractor panic: %v", ext.Platform(), rec)
			}
		}()
		result, err := ext.Extract(ctx, url)
		if err != nil {
			errCh <- err
			return
		}
		resultCh <- result
	}()

	select {
	case result := <-resultCh:
		// Set extract profile if not already set by the extractor.
		if result.ExtractProfile == "" {
			result.ExtractProfile = ProfileNative
		}
		return result, nil
	case err := <-errCh:
		return nil, err
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, Timeout("extraction timed out")
		}
		return nil, ctx.Err()
	}
}
