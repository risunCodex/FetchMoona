package media

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fetchmoona/internal/extract"
	"fetchmoona/internal/netutil"
)

func TestValidateConvertProbeStreamsAudioOnly(t *testing.T) {
	err := validateConvertProbeStreams(convertProbeResult{Streams: []struct {
		CodecType string `json:"codec_type"`
	}{{CodecType: "audio"}}}, true)
	if err != nil {
		t.Fatalf("validateConvertProbeStreams() error = %v", err)
	}
}

func TestValidateConvertProbeStreamsMissingAudio(t *testing.T) {
	err := validateConvertProbeStreams(convertProbeResult{Streams: []struct {
		CodecType string `json:"codec_type"`
	}{{CodecType: "video"}}}, true)
	if err == nil {
		t.Fatal("expected audio validation error")
	}
}

func TestValidateConvertProbeStreamsMissingVideo(t *testing.T) {
	err := validateConvertProbeStreams(convertProbeResult{Streams: []struct {
		CodecType string `json:"codec_type"`
	}{{CodecType: "audio"}}}, false)
	if err == nil {
		t.Fatal("expected video validation error")
	}
}

func TestValidateProbeStreamsRequiresAudio(t *testing.T) {
	err := validateProbeStreams(ffprobeResult{Streams: []struct {
		CodecType string `json:"codec_type"`
		Width     int    `json:"width,omitempty"`
		Height    int    `json:"height,omitempty"`
	}{{CodecType: "video"}}}, true, true)
	if err == nil {
		t.Fatal("expected validation error")
	}
}

func TestValidateProbeStreamsAcceptsAudioVideo(t *testing.T) {
	err := validateProbeStreams(ffprobeResult{Streams: []struct {
		CodecType string `json:"codec_type"`
		Width     int    `json:"width,omitempty"`
		Height    int    `json:"height,omitempty"`
	}{{CodecType: "video"}, {CodecType: "audio"}}}, true, true)
	if err != nil {
		t.Fatalf("validateProbeStreams() error = %v", err)
	}
}

func TestExistingOutputPathReusesDownloadedFile(t *testing.T) {
	base := filepath.Join(t.TempDir(), "video")
	path := base + ".mp4"
	if err := os.WriteFile(path, []byte("demo"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := existingOutputPath(base); got != path {
		t.Fatalf("existingOutputPath() = %q, want %q", got, path)
	}
}

func TestWorkspaceKeyDeterministic(t *testing.T) {
	left := workspaceKey(MergeRequest{URL: "https://example.com", Quality: "720p", Format: "mp4"}, &Selection{SelectedIDs: []string{"18"}})
	right := workspaceKey(MergeRequest{URL: "https://example.com", Quality: "720p", Format: "mp4"}, &Selection{SelectedIDs: []string{"18"}})
	if left == "" || left != right {
		t.Fatalf("workspaceKey() mismatch: %q vs %q", left, right)
	}
}

func TestWorkspaceKeyIncludesCookieHash(t *testing.T) {
	left := workspaceKey(MergeRequest{URL: "https://example.com", CookieHeader: "a=1"}, nil)
	right := workspaceKey(MergeRequest{URL: "https://example.com", CookieHeader: "b=2"}, nil)
	if left == right {
		t.Fatalf("workspaceKey() should differ for different cookies: %q", left)
	}
}

func TestShouldUseDirectCandidateForHTTPS(t *testing.T) {
	merger := &Merger{}
	if !merger.shouldUseDirectCandidate(&Candidate{URL: "https://example.com/video.mp4", Protocol: "https"}) {
		t.Fatal("expected direct candidate for https URL")
	}
	if merger.shouldUseDirectCandidate(&Candidate{URL: "https://example.com/video.m3u8", Protocol: "m3u8_native"}) {
		t.Fatal("expected m3u8 candidate to keep yt-dlp path")
	}
}

func TestMergeFilenameFromExtractUsesSmartFilename(t *testing.T) {
	result := &extract.Result{Filename: "7tr_-_topic_bibibibibi_my_love_remix_3208e5_[DownAria].webm"}
	if got := mergeFilenameFromExtract(result, "mp4"); got != "7tr_-_topic_bibibibibi_my_love_remix_3208e5_[DownAria].mp4" {
		t.Fatalf("mergeFilenameFromExtract() = %q", got)
	}
}

func TestValidateProbeStreamsRejectsMissingVideo(t *testing.T) {
	err := validateProbeStreams(ffprobeResult{Streams: []struct {
		CodecType string `json:"codec_type"`
		Width     int    `json:"width,omitempty"`
		Height    int    `json:"height,omitempty"`
	}{{CodecType: "audio"}}}, true, false)
	if err == nil {
		t.Fatal("expected validation error")
	}
}

func TestBuildYTDLPDownloadArgsPropagatesHeaders(t *testing.T) {
	merger := &Merger{}
	args := merger.buildYTDLPDownloadArgs("https://example.com/post", "18", "out.%(ext)s", MergeRequest{UserAgent: "ua", CookieHeader: "sid=1"}, &Candidate{Referer: "https://example.com/post", Origin: "https://example.com"})
	joined := strings.Join(args, " ")
	for _, want := range []string{"--user-agent ua", "Cookie: sid=1", "Referer: https://example.com/post", "Origin: https://example.com"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args = %q, want %q", joined, want)
		}
	}
}

func TestCookieForExplicitPairSourceKeepsSameHostCookie(t *testing.T) {
	got := netutil.CookieForSameHost("sid=1", "https://cdn.example.com/video.mp4", "https://cdn.example.com/audio.m4a")
	if got != "sid=1" {
		t.Fatalf("CookieForSameHost() = %q", got)
	}
}

func TestCookieForExplicitPairSourceStripsCrossHostCookie(t *testing.T) {
	got := netutil.CookieForSameHost("sid=1", "https://video.example.com/video.mp4", "https://audio.example.com/audio.m4a")
	if got != "" {
		t.Fatalf("CookieForSameHost() = %q", got)
	}
}

func TestBuildYTDLPDownloadArgsNoProgressAbsent(t *testing.T) {
	merger := &Merger{}
	args := merger.buildYTDLPDownloadArgs("https://example.com/video", "18", "out.%(ext)s", MergeRequest{}, nil)
	for _, arg := range args {
		if arg == "--no-progress" {
			t.Fatal("buildYTDLPDownloadArgs must not include --no-progress; it conflicts with --progress prepended by downloadWithYTDLP")
		}
	}
}

func TestFFmpegMuxerForFormat(t *testing.T) {
	if got := ffmpegMuxerForFormat("m4a"); got != "ipod" {
		t.Fatalf("ffmpegMuxerForFormat(m4a) = %q", got)
	}
	if got := ffmpegMuxerForFormat("aac"); got != "adts" {
		t.Fatalf("ffmpegMuxerForFormat(aac) = %q", got)
	}
}
