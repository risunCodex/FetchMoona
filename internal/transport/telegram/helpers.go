package telegram

import (
	"context"
	"html"
	"math/rand/v2"
	"strings"
	"time"
)

// ──────────────────────────────────────────────
// Retry with exponential backoff + jitter
// ──────────────────────────────────────────────

// RetryConfig tunes exponential backoff and jitter for idempotent Telegram operations.
type RetryConfig struct {
	MaxAttempts    int
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
}

func (c RetryConfig) withDefaults() RetryConfig {
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 3
	}
	if c.InitialBackoff <= 0 {
		c.InitialBackoff = 250 * time.Millisecond
	}
	if c.MaxBackoff <= 0 {
		c.MaxBackoff = 3 * time.Second
	}
	return c
}

// ExecuteWithRetry executes an idempotent Telegram action with bounded backoff and jitter.
func ExecuteWithRetry(ctx context.Context, cfg RetryConfig, op func(ctx context.Context) error) error {
	resolved := cfg.withDefaults()
	var lastErr error
	backoff := resolved.InitialBackoff

	for attempt := range resolved.MaxAttempts {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := op(ctx)
		if err == nil {
			return nil
		}
		lastErr = err
		if attempt == resolved.MaxAttempts-1 {
			break
		}

		sleepDuration := backoff
		if duration, hasHint := parseErrorRetryAfter(err); hasHint {
			sleepDuration = duration
		} else {
			jitter := time.Duration(float64(backoff) * (0.75 + 0.5*rand.Float64()))
			sleepDuration = jitter
			backoff *= 2
			if backoff > resolved.MaxBackoff {
				backoff = resolved.MaxBackoff
			}
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(sleepDuration):
		}
	}
	return lastErr
}

func parseErrorRetryAfter(err error) (time.Duration, bool) {
	if err == nil {
		return 0, false
	}
	msg := err.Error()
	if idx := strings.Index(msg, "retry after"); idx >= 0 {
		sub := msg[idx+11:]
		fields := strings.Fields(sub)
		if len(fields) > 0 {
			return ParseRetryAfter(fields[0])
		}
	}
	return 0, false
}

// ──────────────────────────────────────────────
// Progress coalescing
// ──────────────────────────────────────────────

// ProgressCoalescer rate-limits message edits so progress updates do not
// exhaust the Telegram bot API quota, while ensuring the terminal state
// is always delivered immediately.
type ProgressCoalescer struct {
	messenger   Messenger
	chatID      int64
	messageID   int64
	minInterval time.Duration

	lastEdit time.Time
}

// NewProgressCoalescer creates a progress coalescer with a minimum edit interval.
func NewProgressCoalescer(messenger Messenger, chatID, messageID int64, minInterval time.Duration) *ProgressCoalescer {
	if minInterval <= 0 {
		minInterval = 1500 * time.Millisecond
	}
	return &ProgressCoalescer{
		messenger:   messenger,
		chatID:      chatID,
		messageID:   messageID,
		minInterval: minInterval,
	}
}

// Update sends an intermediate progress edit if the minimum interval has elapsed.
func (p *ProgressCoalescer) Update(ctx context.Context, text string) error {
	if p == nil || p.messenger == nil || p.messageID <= 0 {
		return nil
	}
	now := time.Now()
	if now.Sub(p.lastEdit) < p.minInterval {
		return nil
	}
	p.lastEdit = now
	return p.messenger.EditMessage(ctx, p.chatID, p.messageID, text)
}

// Final delivers the final message immediately, ignoring the rate limit interval.
func (p *ProgressCoalescer) Final(ctx context.Context, text string) error {
	if p == nil || p.messenger == nil || p.messageID <= 0 {
		return nil
	}
	p.lastEdit = time.Now()
	return p.messenger.EditMessage(ctx, p.chatID, p.messageID, text)
}

// ──────────────────────────────────────────────
// Telegram message formatting
// ──────────────────────────────────────────────

// formatTelegramMessage turns a final extraction description into Telegram
// HTML. It quotes the whole description and translates complete **bold** pairs
// after escaping source text, so user-supplied titles cannot inject markup.
func formatTelegramMessage(text string) string {
	if text == "" {
		return ""
	}

	var out strings.Builder
	out.Grow(len(text) + len("<blockquote></blockquote>"))
	out.WriteString("<blockquote>")
	for {
		start := strings.Index(text, "**")
		if start < 0 {
			out.WriteString(html.EscapeString(text))
			break
		}
		out.WriteString(html.EscapeString(text[:start]))
		text = text[start+2:]

		end := strings.Index(text, "**")
		if end <= 0 {
			out.WriteString("**")
			out.WriteString(html.EscapeString(text))
			break
		}
		out.WriteString("<b>")
		out.WriteString(html.EscapeString(text[:end]))
		out.WriteString("</b>")
		text = text[end+2:]
	}
	out.WriteString("</blockquote>")
	return out.String()
}
