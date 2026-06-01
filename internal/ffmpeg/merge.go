package ffmpeg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"fetchmoona/internal/media"
)

// MergeConfig configures a video+audio merge operation.
type MergeConfig struct {
	VideoPath  string // input video file
	AudioPath  string // input audio file
	OutputPath string // final output path
	Format     string // output format (mp4, webm, mkv)
}

// Merge combines a video and audio file into a single muxed output.
// Uses copy codecs (no re-encoding) for speed.
func Merge(ctx context.Context, cfg MergeConfig) error {
	if !Available() {
		return fmt.Errorf("merge: ffmpeg binary not found, install ffmpeg to enable media merging")
	}

	// Validate paths against ffmpeg protocol injection.
	for _, p := range []string{cfg.VideoPath, cfg.AudioPath, cfg.OutputPath} {
		if err := validatePath(p); err != nil {
			return err
		}
	}

	format, err := ValidateMergeFormat(cfg.Format)
	if err != nil {
		return err
	}

	// Write to .part first, then atomic rename
	part := cfg.OutputPath + ".part"
	defer os.Remove(part)

	args := buildMergeArgs(cfg.VideoPath, cfg.AudioPath, format, part)
	output, err := Run(ctx, args...)
	if err != nil {
		return fmt.Errorf("merge failed: %w\noutput: %s", err, truncate(output, 300))
	}

	// Verify output exists and has content
	info, err := os.Stat(part)
	if err != nil || info.Size() == 0 {
		return fmt.Errorf("merge: ffmpeg produced empty or missing output file at %s", part)
	}

	// Ensure output directory exists
	if dir := filepath.Dir(cfg.OutputPath); dir != "" {
		os.MkdirAll(dir, 0o755)
	}

	return os.Rename(part, cfg.OutputPath)
}

// buildMergeArgs constructs ffmpeg arguments for a video+audio merge.
func buildMergeArgs(video, audio, format, output string) []string {
	muxer := media.MuxerName(format)
	args := []string{
		"-y",
		"-i", video,
		"-i", audio,
		"-c:v", "copy",
		"-c:a", "copy",
		"-map", "0:v:0",
		"-map", "1:a:0",
		"-f", muxer,
	}
	// Only add -movflags for MP4/MOV containers (not webm, mkv, etc.)
	if format == "" || format == "mp4" || format == "mov" {
		args = append(args, "-movflags", "+faststart")
	}
	args = append(args, output)
	return args
}
