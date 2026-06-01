package ffmpeg

import (
	"fmt"
	"strings"
)

var mergeFormats = map[string]struct{}{
	"mp4": {}, "webm": {}, "mkv": {}, "mov": {},
}

var audioFormats = map[string]struct{}{
	"mp3": {}, "m4a": {}, "aac": {}, "opus": {}, "ogg": {}, "flac": {}, "wav": {},
}

var videoFormats = map[string]struct{}{
	"mp4": {}, "webm": {}, "mkv": {}, "mov": {},
}

// NormalizeFormat lowercases, trims, and strips a leading dot from a format string.
func NormalizeFormat(format string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(format)), ".")
}

// ValidateMergeFormat normalizes and validates a merge container format.
func ValidateMergeFormat(format string) (string, error) {
	format = NormalizeFormat(format)
	if format == "" {
		format = "mp4"
	}
	if _, ok := mergeFormats[format]; !ok {
		return "", fmt.Errorf("unsupported merge format %q", format)
	}
	return format, nil
}

// ValidateConvertFormat normalizes and validates a convert target format.
func ValidateConvertFormat(format string, audioOnly bool) (string, error) {
	format = NormalizeFormat(format)
	if format == "" {
		if audioOnly {
			format = "mp3"
		} else {
			format = "mp4"
		}
	}
	allowed := videoFormats
	if audioOnly {
		allowed = audioFormats
	}
	if _, ok := allowed[format]; !ok {
		return "", fmt.Errorf("unsupported convert format %q", format)
	}
	return format, nil
}
