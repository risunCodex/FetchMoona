package media

import (
	"fmt"
	"strconv"
	"strings"
)

// Standard resolution tiers for quality labeling.
var resolutionTiers = []struct {
	Height int
	Label  string
}{
	{2160, "4K"},
	{1440, "2K"},
	{1080, "1080p"},
	{720, "720p"},
	{480, "480p"},
	{360, "360p"},
	{240, "240p"},
	{144, "144p"},
}

// QualityLabel generates a human-readable quality label from dimensions.
// For video: "1080p (HD)", "720p", "480p (SD)", etc.
// For images: "1080x1920", "original" if no dimensions.
func QualityLabel(width, height int, isVideo bool) string {
	if width <= 0 && height <= 0 {
		return "original"
	}
	if !isVideo {
		return fmt.Sprintf("%dx%d", width, height)
	}
	h := height
	if h <= 0 {
		h = width // fallback for square/portrait
	}
	for _, tier := range resolutionTiers {
		if h >= tier.Height {
			return tier.Label
		}
	}
	return fmt.Sprintf("%dp", h)
}

// qualityURLPattern maps a precomputed URL substring to its quality label.
// Built once at package init to avoid per-call string/slice allocation.
type qualityURLPattern struct {
	pattern string
	label   string
}

var qualityURLPatterns = func() []qualityURLPattern {
	out := make([]qualityURLPattern, 0, len(resolutionTiers)*4)
	for _, tier := range resolutionTiers {
		hs := strconv.Itoa(tier.Height)
		for _, p := range []string{"_" + hs + "p", "_" + hs + "w", "/" + hs + "x", "x" + hs + "/"} {
			out = append(out, qualityURLPattern{pattern: p, label: tier.Label})
		}
	}
	return out
}()

// QualityFromURL tries to extract a quality label from common URL patterns.
// Looks for patterns like /720x1280/, _720p, _1080w, etc.
func QualityFromURL(rawURL string) string {
	lower := strings.ToLower(rawURL)
	for _, qp := range qualityURLPatterns {
		if strings.Contains(lower, qp.pattern) {
			return qp.label
		}
	}
	return ""
}

// ParseHeight extracts the numeric height from a quality string like "1080p", "720".
func ParseHeight(quality string) int {
	s := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(quality)), "p")
	h, _ := strconv.Atoi(s)
	return h
}

// NearestTier returns the closest standard resolution tier for a given height.
func NearestTier(height int) string {
	if height <= 0 {
		return "original"
	}
	best := ""
	bestDiff := int(^uint(0) >> 1) // max int
	for _, tier := range resolutionTiers {
		diff := abs(height - tier.Height)
		if diff < bestDiff {
			bestDiff = diff
			best = tier.Label
		}
	}
	return best
}

// IsHD reports whether the height qualifies as HD (720p or above).
func IsHD(height int) bool {
	return height >= 720
}

// Dimensions holds width and height as a pair.
type Dimensions struct {
	Width  int
	Height int
}

// AspectRatio returns the simplified aspect ratio string (e.g., "16:9", "9:16", "1:1").
func (d Dimensions) AspectRatio() string {
	if d.Width <= 0 || d.Height <= 0 {
		return ""
	}
	g := gcd(d.Width, d.Height)
	return fmt.Sprintf("%d:%d", d.Width/g, d.Height/g)
}

// IsPortrait reports whether the media is taller than wide.
func (d Dimensions) IsPortrait() bool {
	return d.Height > d.Width
}

// IsLandscape reports whether the media is wider than tall.
func (d Dimensions) IsLandscape() bool {
	return d.Width > d.Height
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}
