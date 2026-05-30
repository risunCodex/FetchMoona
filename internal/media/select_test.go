package media

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSelect_Progressive(t *testing.T) {
	sources := []Source{
		{URL: "https://cdn.com/720.mp4", Ext: "mp4", Height: 720, HasVideo: true, HasAudio: true, Protocol: "https"},
		{URL: "https://cdn.com/1080.mp4", Ext: "mp4", Height: 1080, HasVideo: true, HasAudio: true, Protocol: "https"},
	}
	sel := Select(sources, SelectOptions{Quality: "1080p"})
	assert.Equal(t, ModeProgressive, sel.Mode)
	require.NotNil(t, sel.Video)
	assert.Equal(t, 1080, sel.Video.Height)
	assert.False(t, sel.NeedsMerge())
}

func TestSelect_Separate(t *testing.T) {
	sources := []Source{
		{URL: "https://cdn.com/v_1080.mp4", Ext: "mp4", Height: 1080, HasVideo: true, HasAudio: false, Protocol: "https"},
		{URL: "https://cdn.com/a.m4a", Ext: "m4a", HasVideo: false, HasAudio: true, Protocol: "https"},
	}
	sel := Select(sources, SelectOptions{Quality: "1080p"})
	assert.Equal(t, ModeSeparate, sel.Mode)
	require.NotNil(t, sel.Video)
	require.NotNil(t, sel.Audio)
	assert.Equal(t, 1080, sel.Video.Height)
	assert.True(t, sel.NeedsMerge())
}

func TestSelect_AudioOnly(t *testing.T) {
	sources := []Source{
		{URL: "https://cdn.com/v.mp4", Ext: "mp4", Height: 1080, HasVideo: true, HasAudio: true, Protocol: "https"},
		{URL: "https://cdn.com/a.m4a", Ext: "m4a", HasVideo: false, HasAudio: true, Protocol: "https", FileSize: 5000},
	}
	sel := Select(sources, SelectOptions{AudioOnly: true})
	assert.Equal(t, ModeAudioOnly, sel.Mode)
	require.NotNil(t, sel.Audio)
	assert.Equal(t, "m4a", sel.Audio.Ext)
}

func TestSelect_PrefersContainer(t *testing.T) {
	sources := []Source{
		{URL: "https://cdn.com/v.webm", Ext: "webm", Height: 1080, HasVideo: true, HasAudio: true, Protocol: "https"},
		{URL: "https://cdn.com/v.mp4", Ext: "mp4", Height: 1080, HasVideo: true, HasAudio: true, Protocol: "https"},
	}
	sel := Select(sources, SelectOptions{Format: "mp4"})
	require.NotNil(t, sel.Video)
	assert.Equal(t, "mp4", sel.Video.Ext)
}

func TestSelect_PrefersHTTPS(t *testing.T) {
	sources := []Source{
		{URL: "https://cdn.com/v.mp4", Ext: "mp4", Height: 720, HasVideo: true, HasAudio: true, Protocol: "m3u8"},
		{URL: "https://cdn.com/v2.mp4", Ext: "mp4", Height: 720, HasVideo: true, HasAudio: true, Protocol: "https"},
	}
	sel := Select(sources, SelectOptions{})
	require.NotNil(t, sel.Video)
	assert.Equal(t, "https", sel.Video.Protocol)
}

func TestSelect_ClosestQuality(t *testing.T) {
	sources := []Source{
		{URL: "https://cdn.com/360.mp4", Ext: "mp4", Height: 360, HasVideo: true, HasAudio: true, Protocol: "https"},
		{URL: "https://cdn.com/720.mp4", Ext: "mp4", Height: 720, HasVideo: true, HasAudio: true, Protocol: "https"},
		{URL: "https://cdn.com/1080.mp4", Ext: "mp4", Height: 1080, HasVideo: true, HasAudio: true, Protocol: "https"},
	}
	sel := Select(sources, SelectOptions{Quality: "720p"})
	require.NotNil(t, sel.Video)
	assert.Equal(t, 720, sel.Video.Height)
}

func TestSelect_Empty(t *testing.T) {
	sel := Select(nil, SelectOptions{})
	assert.Nil(t, sel.Video)
	assert.Nil(t, sel.Audio)
}

func TestSelect_FallbackDirect(t *testing.T) {
	sources := []Source{
		{URL: "https://cdn.com/img.jpg", Ext: "jpg", HasVideo: false, HasAudio: false},
	}
	sel := Select(sources, SelectOptions{})
	assert.Equal(t, ModeDirect, sel.Mode)
	require.NotNil(t, sel.Video)
}

func TestSource_InferProfile(t *testing.T) {
	assert.Equal(t, ProfileProgressive, Source{Ext: "mp4", HasVideo: true, HasAudio: true, Protocol: "https"}.InferProfile())
	assert.Equal(t, ProfileVideoOnly, Source{Ext: "mp4", HasVideo: true, HasAudio: false}.InferProfile())
	assert.Equal(t, ProfileAudioOnly, Source{Ext: "m4a", HasVideo: false, HasAudio: true}.InferProfile())
	assert.Equal(t, ProfileImage, Source{Ext: "jpg"}.InferProfile())
	assert.Equal(t, ProfileAdaptive, Source{Ext: "mp4", HasVideo: true, HasAudio: true, Protocol: "m3u8"}.InferProfile())
}

func TestSelectionMode_String(t *testing.T) {
	assert.Equal(t, "progressive", ModeProgressive.String())
	assert.Equal(t, "separate", ModeSeparate.String())
	assert.Equal(t, "audio_only", ModeAudioOnly.String())
}
