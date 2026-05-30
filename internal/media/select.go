package media

import "strings"

// StreamProfile classifies how a media source is packaged.
type StreamProfile int

const (
	ProfileProgressive StreamProfile = iota // muxed video+audio in one file
	ProfileAdaptive                         // separate streams (DASH/HLS)
	ProfileVideoOnly                        // video without audio
	ProfileAudioOnly                        // audio only
	ProfileImage                            // static image
)

func (p StreamProfile) String() string {
	switch p {
	case ProfileProgressive:
		return "progressive"
	case ProfileAdaptive:
		return "adaptive"
	case ProfileVideoOnly:
		return "video_only"
	case ProfileAudioOnly:
		return "audio_only"
	case ProfileImage:
		return "image"
	default:
		return "unknown"
	}
}

// Source represents a single downloadable media stream with full metadata.
type Source struct {
	URL       string
	Quality   string
	Ext       string
	Width     int
	Height    int
	FileSize  int64
	HasAudio  bool
	HasVideo  bool
	Protocol  string // "https", "m3u8_native", "dash"
	Container string // "mp4", "webm", "m4a"
	FormatID  string // platform-specific format identifier
	Referer   string
}

// InferProfile determines the StreamProfile from source metadata.
func (s Source) InferProfile() StreamProfile {
	if IsImageFormat(s.Ext) {
		return ProfileImage
	}
	if s.HasVideo && s.HasAudio {
		if s.Protocol == "https" || s.Protocol == "" {
			return ProfileProgressive
		}
		return ProfileAdaptive
	}
	if s.HasVideo && !s.HasAudio {
		return ProfileVideoOnly
	}
	if s.HasAudio && !s.HasVideo {
		return ProfileAudioOnly
	}
	// Guess from extension
	if IsAudioFormat(s.Ext) {
		return ProfileAudioOnly
	}
	return ProfileProgressive
}

// Selection is the result of the selector — what to download.
type Selection struct {
	Mode  SelectionMode
	Video *Source // primary video/progressive source
	Audio *Source // separate audio (only for ModeSeparate)
}

// SelectionMode describes how the selected media should be handled.
type SelectionMode int

const (
	ModeProgressive SelectionMode = iota // single file, ready to use
	ModeSeparate                         // video + audio, needs merge
	ModeAudioOnly                        // audio extraction
	ModeDirect                           // direct URL, no processing
)

func (m SelectionMode) String() string {
	switch m {
	case ModeProgressive:
		return "progressive"
	case ModeSeparate:
		return "separate"
	case ModeAudioOnly:
		return "audio_only"
	case ModeDirect:
		return "direct"
	default:
		return "unknown"
	}
}

// NeedsMerge reports whether the selection requires ffmpeg merge.
func (s Selection) NeedsMerge() bool {
	return s.Mode == ModeSeparate && s.Video != nil && s.Audio != nil
}

// SelectOptions configures the source selection.
type SelectOptions struct {
	Quality   string // target quality: "1080p", "720p", "best", "worst"
	Format    string // preferred container: "mp4", "webm"
	AudioOnly bool   // extract audio only
}

// Select picks the best source(s) from a list based on the requested quality and format.
// Returns a Selection describing what to download and whether merging is needed.
func Select(sources []Source, opts SelectOptions) Selection {
	if len(sources) == 0 {
		return Selection{}
	}

	if opts.AudioOnly {
		return selectAudio(sources)
	}

	targetHeight := ParseHeight(opts.Quality)
	container := strings.ToLower(opts.Format)

	// Try progressive first (single file with video+audio)
	if prog := pickProgressive(sources, targetHeight, container); prog != nil {
		return Selection{Mode: ModeProgressive, Video: prog}
	}

	// Try video-only + separate audio (needs merge)
	video := pickVideo(sources, targetHeight, container)
	audio := pickAudioSource(sources, container)
	if video != nil && audio != nil {
		return Selection{Mode: ModeSeparate, Video: video, Audio: audio}
	}
	if video != nil {
		return Selection{Mode: ModeProgressive, Video: video}
	}

	// Fallback: return the first source as-is
	first := sources[0]
	return Selection{Mode: ModeDirect, Video: &first}
}

func selectAudio(sources []Source) Selection {
	var best *Source
	for i := range sources {
		s := &sources[i]
		if !s.HasAudio {
			continue
		}
		if best == nil || betterAudio(s, best) {
			best = s
		}
	}
	if best == nil && len(sources) > 0 {
		best = &sources[0]
	}
	return Selection{Mode: ModeAudioOnly, Audio: best}
}

func pickProgressive(sources []Source, targetHeight int, container string) *Source {
	var best *Source
	for i := range sources {
		s := &sources[i]
		if !s.HasVideo || !s.HasAudio {
			continue
		}
		if s.Protocol != "https" && s.Protocol != "" {
			continue // skip adaptive streams
		}
		if best == nil || betterVideo(s, best, targetHeight, container) {
			best = s
		}
	}
	return best
}

func pickVideo(sources []Source, targetHeight int, container string) *Source {
	var best *Source
	for i := range sources {
		s := &sources[i]
		if !s.HasVideo {
			continue
		}
		if best == nil || betterVideo(s, best, targetHeight, container) {
			best = s
		}
	}
	return best
}

func pickAudioSource(sources []Source, container string) *Source {
	var best *Source
	for i := range sources {
		s := &sources[i]
		if !s.HasAudio || s.HasVideo {
			continue // want audio-only streams
		}
		if best == nil || betterAudio(s, best) {
			best = s
		}
	}
	return best
}

// betterVideo returns true if a is a better video choice than b.
func betterVideo(a, b *Source, targetHeight int, container string) bool {
	// Prefer matching container
	if container != "" {
		aMatch := strings.EqualFold(a.Ext, container)
		bMatch := strings.EqualFold(b.Ext, container)
		if aMatch != bMatch {
			return aMatch
		}
	}

	// Prefer closer to target height
	if targetHeight > 0 && a.Height != b.Height {
		aDiff := abs(a.Height - targetHeight)
		bDiff := abs(b.Height - targetHeight)
		if aDiff != bDiff {
			return aDiff < bDiff
		}
	}

	// Prefer https over adaptive protocols
	aProto := protocolRank(a.Protocol)
	bProto := protocolRank(b.Protocol)
	if aProto != bProto {
		return aProto < bProto
	}

	// Prefer progressive (has audio)
	if a.HasAudio != b.HasAudio {
		return a.HasAudio
	}

	// Prefer higher resolution
	if a.Height != b.Height {
		return a.Height > b.Height
	}

	// Prefer larger file (usually better quality)
	return a.FileSize > b.FileSize
}

// betterAudio returns true if a is a better audio choice than b.
func betterAudio(a, b *Source) bool {
	// Prefer m4a/mp4 audio (better compatibility)
	aM4A := a.Ext == "m4a" || a.Ext == "mp4"
	bM4A := b.Ext == "m4a" || b.Ext == "mp4"
	if aM4A != bM4A {
		return aM4A
	}

	// Prefer https
	if protocolRank(a.Protocol) != protocolRank(b.Protocol) {
		return protocolRank(a.Protocol) < protocolRank(b.Protocol)
	}

	// Prefer larger (higher bitrate)
	return a.FileSize > b.FileSize
}

func protocolRank(protocol string) int {
	switch strings.ToLower(protocol) {
	case "https", "http", "":
		return 0
	case "dash_segments":
		return 1
	case "m3u8_native", "m3u8":
		return 2
	case "dash":
		return 3
	default:
		return 4
	}
}
