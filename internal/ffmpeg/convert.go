package ffmpeg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"fetchmoona/internal/media"
)

// ConvertConfig configures a format conversion operation.
type ConvertConfig struct {
	InputPath  string // source file
	OutputPath string // destination file
	Format     string // target format (mp3, m4a, opus, webm, mp4, etc.)
	AudioOnly  bool   // extract audio only (strip video)
}

// Convert transcodes a media file to a different format using ffmpeg.
func Convert(ctx context.Context, cfg ConvertConfig) error {
	if !Available() {
		return fmt.Errorf("convert: ffmpeg binary not found, install ffmpeg to enable format conversion")
	}

	// Validate paths against ffmpeg protocol injection.
	for _, p := range []string{cfg.InputPath, cfg.OutputPath} {
		if err := validatePath(p); err != nil {
			return err
		}
	}

	format := cfg.Format
	if format == "" {
		if cfg.AudioOnly {
			format = "mp3"
		} else {
			format = "mp4"
		}
	}

	part := cfg.OutputPath + ".part"
	defer os.Remove(part)

	args := buildConvertArgs(cfg.InputPath, format, cfg.AudioOnly, part)
	output, err := Run(ctx, args...)
	if err != nil {
		return fmt.Errorf("convert failed: %w\noutput: %s", err, truncate(output, 300))
	}

	info, err := os.Stat(part)
	if err != nil || info.Size() == 0 {
		return fmt.Errorf("convert: ffmpeg produced empty or missing output file at %s", part)
	}

	if dir := filepath.Dir(cfg.OutputPath); dir != "" {
		os.MkdirAll(dir, 0o755)
	}

	return os.Rename(part, cfg.OutputPath)
}

// buildConvertArgs constructs ffmpeg arguments for format conversion.
func buildConvertArgs(input, format string, audioOnly bool, output string) []string {
	muxer := media.MuxerName(format)

	if audioOnly {
		codec := audioCodecFor(format)
		args := []string{"-y", "-i", input, "-vn"}
		if codec == "copy" {
			args = append(args, "-c:a", "copy")
		} else {
			args = append(args, "-c:a", codec, "-b:a", audioBitrateFor(format))
		}
		args = append(args, "-f", muxer, output)
		return args
	}

	// Video conversion — prefer copy codecs, re-encode only if container incompatible
	args := []string{"-y", "-i", input}
	if canCopyToContainer(format) {
		args = append(args, "-c:v", "copy", "-c:a", "copy")
	} else {
		args = append(args, "-c:v", "libx264", "-preset", "fast", "-crf", "23")
		args = append(args, "-c:a", "aac", "-b:a", "192k")
	}
	if format == "mp4" {
		args = append(args, "-movflags", "+faststart")
	}
	args = append(args, "-f", muxer, output)
	return args
}

// audioCodecFor returns the appropriate audio codec for a target format.
func audioCodecFor(format string) string {
	switch format {
	case "mp3":
		return "libmp3lame"
	case "m4a", "aac":
		return "aac"
	case "opus":
		return "libopus"
	case "ogg":
		return "libvorbis"
	case "flac":
		return "flac"
	case "wav":
		return "pcm_s16le"
	default:
		return "copy"
	}
}

// audioBitrateFor returns a sensible default bitrate for audio formats.
func audioBitrateFor(format string) string {
	switch format {
	case "mp3":
		return "192k"
	case "m4a", "aac":
		return "192k"
	case "opus":
		return "128k"
	case "ogg":
		return "192k"
	default:
		return "192k"
	}
}

// canCopyToContainer reports whether stream copy is generally safe for this container.
func canCopyToContainer(format string) bool {
	switch format {
	case "mp4", "mkv", "mov", "ts":
		return true
	default:
		return false
	}
}
