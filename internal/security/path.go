package security

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// unsafeChars matches filesystem-dangerous characters only.
// Preserves Unicode letters/digits (CJK, emoji, etc.) while blocking:
// / \ : * ? " < > | and control chars.
var unsafeChars = regexp.MustCompile(`[/\\:*?"<>|]`)

// windowsReserved contains Windows reserved device names.
var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true,
	"COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true,
	"LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// SafeFilename sanitizes a raw filename:
// - Strips path components (only basename)
// - Replaces unsafe chars with underscore
// - Blocks Windows reserved names (CON, PRN, AUX, NUL, COM1-9, LPT1-9)
// - Limits length to 255 chars
// - Returns error if result is empty after sanitization
func SafeFilename(raw string) (string, error) {
	// Strip path components - take only the basename
	name := filepath.Base(raw)

	// Handle edge cases from filepath.Base
	if name == "." || name == string(filepath.Separator) {
		return "", fmt.Errorf("path: filename is empty after stripping directory components from %q", raw)
	}

	// Remove control characters
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)

	// Replace unsafe characters with underscore
	cleaned = unsafeChars.ReplaceAllString(cleaned, "_")

	// Trim leading/trailing whitespace and dots
	cleaned = strings.TrimSpace(cleaned)
	cleaned = strings.Trim(cleaned, ".")

	// Check if empty after sanitization
	if cleaned == "" {
		return "", fmt.Errorf("path: filename is empty after sanitization of %q, no valid characters remain", raw)
	}

	// Check Windows reserved names (case-insensitive, with or without extension)
	baseName := cleaned
	if idx := strings.IndexByte(baseName, '.'); idx != -1 {
		baseName = baseName[:idx]
	}
	if windowsReserved[strings.ToUpper(baseName)] {
		return "", fmt.Errorf("path: reserved filename %q", cleaned)
	}

	// Limit length to 255 bytes using rune-safe truncation
	if len(cleaned) > 255 {
		runes := []rune(cleaned)
		for len(string(runes)) > 255 {
			runes = runes[:len(runes)-1]
		}
		cleaned = string(runes)
	}

	return cleaned, nil
}

// SafePath validates that joining baseDir + filename doesn't escape baseDir.
// Returns the cleaned absolute path, or error if traversal detected.
func SafePath(baseDir, filename string) (string, error) {
	// 1. Clean and absolutize baseDir
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", fmt.Errorf("path: failed to resolve base directory: %w", err)
	}
	absBase = filepath.Clean(absBase)

	// 2. SafeFilename on filename
	safeName, err := SafeFilename(filename)
	if err != nil {
		return "", err
	}

	// 3. Join and clean
	joined := filepath.Join(absBase, safeName)
	joined = filepath.Clean(joined)

	// 4. Check result starts with baseDir (HasPrefix after filepath.Clean)
	// Ensure the base has a trailing separator for proper prefix matching
	if !strings.HasPrefix(joined, absBase+string(filepath.Separator)) && joined != absBase {
		return "", fmt.Errorf("path: traversal detected: %q escapes base %q", filename, baseDir)
	}

	return joined, nil
}
