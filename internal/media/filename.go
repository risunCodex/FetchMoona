package media

import (
	"crypto/sha1"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"fetchmoona/internal/security"
)

// FilenameConfig controls how filenames are generated.
type FilenameConfig struct {
	Author   string // @handle or display name
	Title    string // post caption or title
	PostID   string // unique post identifier
	Platform string // platform name
	Ext      string // file extension without dot
	MaxLen   int    // max total filename length (default 180)
}

// BuildFilename generates a deterministic, safe filename from media metadata.
// Pattern: {author}_{title}_{hash}_[DownAria].{ext}
// Falls back gracefully when fields are missing.
func BuildFilename(cfg FilenameConfig) string {
	if cfg.MaxLen <= 0 {
		cfg.MaxLen = 180
	}
	if cfg.Ext == "" {
		cfg.Ext = "mp4"
	}

	author := sanitizeComponent(cfg.Author, 30)
	title := sanitizeComponent(cfg.Title, 60)
	hash := shortHash(cfg.PostID, cfg.Platform, cfg.Author)

	// Build base: author_title_hash_[DownAria]
	parts := []string{}
	if author != "" {
		parts = append(parts, author)
	}
	if title != "" {
		parts = append(parts, title)
	}
	parts = append(parts, hash)
	parts = append(parts, "[DownAria.vercel.app]")

	base := strings.Join(parts, "_")

	// Truncate if needed (preserve hash + brand suffix)
	suffix := "_" + hash + "_[DownAria.vercel.app]." + cfg.Ext
	maxBase := cfg.MaxLen - len(suffix) - len("."+cfg.Ext)
	if maxBase < 10 {
		maxBase = 10
	}

	full := base + "." + cfg.Ext
	if len(full) > cfg.MaxLen {
		// Truncate the combined author_title portion
		combined := author
		if title != "" {
			if combined != "" {
				combined += "_" + title
			} else {
				combined = title
			}
		}
		if len(combined) > maxBase {
			combined = strings.TrimSpace(combined[:maxBase])
		}
		if combined != "" {
			full = combined + suffix
		} else {
			full = hash + "_[DownAria.vercel.app]." + cfg.Ext
		}
	}

	return SafeFilename(full)
}

// SafeFilename sanitizes any string into a safe filename.
// Delegates to security.SafeFilename; returns "download" on error.
func SafeFilename(name string) string {
	safe, err := security.SafeFilename(name)
	if err != nil {
		return "download"
	}
	return safe
}

// sanitizeComponent cleans a single filename component (author or title).
func sanitizeComponent(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "@")

	// Remove URLs
	s = reURL.ReplaceAllString(s, "")

	// Remove hashtags
	s = reHashtag.ReplaceAllString(s, "")

	// Strip control chars and problematic punctuation
	var b strings.Builder
	for _, r := range s {
		switch {
		case unicode.IsControl(r):
			continue
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|':
			b.WriteRune('_')
		case unicode.IsSpace(r):
			b.WriteRune(' ')
		default:
			b.WriteRune(r)
		}
	}
	s = b.String()

	// Collapse whitespace
	s = reMultiSpace.ReplaceAllString(s, " ")
	s = strings.TrimSpace(s)

	// Replace spaces with underscores for filename
	s = strings.ReplaceAll(s, " ", "_")

	// Truncate by rune count (not byte count) to preserve CJK/emoji characters
	runes := []rune(s)
	if len(runes) > maxLen {
		s = strings.TrimRight(string(runes[:maxLen]), "_")
	}
	return s
}

// shortHash generates a 6-char hex hash from the given values.
func shortHash(values ...string) string {
	h := sha1.New()
	for _, v := range values {
		h.Write([]byte(v))
	}
	return fmt.Sprintf("%x", h.Sum(nil))[:6]
}

var (
	reMultiSpace = regexp.MustCompile(`\s{2,}`)
	reURL        = regexp.MustCompile(`https?://\S+`)
	reHashtag    = regexp.MustCompile(`#\S+`)
)
