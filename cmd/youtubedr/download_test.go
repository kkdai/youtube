package main

import (
	"errors"
	"testing"

	"github.com/kkdai/youtube/v2"
	"github.com/stretchr/testify/require"
)

func TestResolveDownloadTarget(t *testing.T) {
	tests := []struct {
		name           string
		input          string
		wantID         string
		wantIsPlaylist bool
		wantErr        bool
	}{
		{
			name:           "bare 11-char video ID",
			input:          "rFejpH_tAHM",
			wantID:         "rFejpH_tAHM",
			wantIsPlaylist: false,
		},
		{
			name:           "video ID starting with dash",
			input:          "-9BsEvS2uHU",
			wantID:         "-9BsEvS2uHU",
			wantIsPlaylist: false,
		},
		{
			name:           "watch URL",
			input:          "https://www.youtube.com/watch?v=rFejpH_tAHM",
			wantID:         "rFejpH_tAHM",
			wantIsPlaylist: false,
		},
		{
			name:           "watch URL with list param stays single video",
			input:          "https://www.youtube.com/watch?v=9UL390els7M&list=PLqAfPOrmacr963ATEroh67fbvjmTzTEx5",
			wantID:         "9UL390els7M",
			wantIsPlaylist: false,
		},
		{
			name:           "watch URL with list param before v param stays single video",
			input:          "https://www.youtube.com/watch?list=PLqAfPOrmacr963ATEroh67fbvjmTzTEx5&v=9UL390els7M",
			wantID:         "9UL390els7M",
			wantIsPlaylist: false,
		},
		{
			name:           "youtu.be URL",
			input:          "https://youtu.be/rFejpH_tAHM",
			wantID:         "rFejpH_tAHM",
			wantIsPlaylist: false,
		},
		{
			name:           "youtu.be URL with list param stays single video",
			input:          "https://youtu.be/9UL390els7M?list=PLqAfPOrmacr963ATEroh67fbvjmTzTEx5",
			wantID:         "9UL390els7M",
			wantIsPlaylist: false,
		},
		{
			name:           "shorts URL",
			input:          "https://www.youtube.com/shorts/9UL390els7M",
			wantID:         "9UL390els7M",
			wantIsPlaylist: false,
		},
		{
			name:           "shorts URL with list param stays single video",
			input:          "https://www.youtube.com/shorts/9UL390els7M?list=PLqAfPOrmacr963ATEroh67fbvjmTzTEx5",
			wantID:         "9UL390els7M",
			wantIsPlaylist: false,
		},
		{
			name:           "pure playlist ID",
			input:          "PLqAfPOrmacr963ATEroh67fbvjmTzTEx5",
			wantID:         "PLqAfPOrmacr963ATEroh67fbvjmTzTEx5",
			wantIsPlaylist: true,
		},
		{
			name:           "short 13-char playlist ID",
			input:          "RD-T4THwne8IE",
			wantID:         "RD-T4THwne8IE",
			wantIsPlaylist: true,
		},
		{
			name:           "playlist URL",
			input:          "https://www.youtube.com/playlist?list=PLqAfPOrmacr963ATEroh67fbvjmTzTEx5",
			wantID:         "PLqAfPOrmacr963ATEroh67fbvjmTzTEx5",
			wantIsPlaylist: true,
		},
		{
			name:           "playlist URL with extra params",
			input:          "https://www.youtube.com/playlist?list=PLqAfPOrmacr963ATEroh67fbvjmTzTEx5&si=abc123",
			wantID:         "PLqAfPOrmacr963ATEroh67fbvjmTzTEx5",
			wantIsPlaylist: true,
		},
		{
			name:    "invalid playlist URL",
			input:   "https://www.youtube.com/playlist?list=short",
			wantErr: true,
		},
		{
			name:    "empty input",
			input:   "",
			wantErr: true,
		},
		{
			name:    "too short ID",
			input:   "abc",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, isPlaylist, err := resolveDownloadTarget(tc.input)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantID, id)
			require.Equal(t, tc.wantIsPlaylist, isPlaylist)
		})
	}
}

func TestIndexedFilename(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		index    int
		want     string
	}{
		{name: "empty", filename: "", index: 1, want: ""},
		{name: "with extension", filename: "foo.mp4", index: 1, want: "foo-1.mp4"},
		{name: "second index", filename: "foo.mp4", index: 2, want: "foo-2.mp4"},
		{name: "without extension", filename: "foo", index: 3, want: "foo-3"},
		{name: "multiple dots", filename: "my.video.mkv", index: 4, want: "my.video-4.mkv"},
		{name: "with directory", filename: "dir/foo.mp4", index: 5, want: "dir/foo-5.mp4"},
		{name: "directory with dot and no file ext", filename: "dir.v1/foo", index: 6, want: "dir.v1/foo-6"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, indexedFilename(tc.filename, tc.index))
		})
	}
}

func TestDownloadPlaylistEntries_ContinuesOnErrorAndComputesIndependentNames(t *testing.T) {
	entries := []*youtube.PlaylistEntry{
		{ID: "vid1"},
		{ID: "vid2"},
		{ID: "vid3"},
	}

	type call struct {
		id   string
		file string
	}
	var calls []call
	errBoom := errors.New("boom")

	err := downloadPlaylistEntries(entries, "out.mp4", func(id, file string) error {
		calls = append(calls, call{id: id, file: file})
		if id == "vid2" {
			return errBoom
		}
		return nil
	})

	require.Equal(t, []call{
		{id: "vid1", file: "out-1.mp4"},
		{id: "vid2", file: "out-2.mp4"},
		{id: "vid3", file: "out-3.mp4"},
	}, calls)
	require.Error(t, err)
	require.ErrorIs(t, err, errBoom)
	require.Contains(t, err.Error(), "vid2")
}

func TestShouldDownloadComposite(t *testing.T) {
	videoOnly := &youtube.Format{ItagNo: 134, MimeType: `video/mp4; codecs="avc1.4d401e"`, AudioChannels: 0}
	videoOnlyWebm := &youtube.Format{ItagNo: 243, MimeType: `video/webm; codecs="vp9"`, AudioChannels: 0}
	muxed := &youtube.Format{ItagNo: 18, MimeType: `video/mp4; codecs="avc1.42001E, mp4a.40.2"`, AudioChannels: 2}
	audioOnly := &youtube.Format{ItagNo: 140, MimeType: `audio/mp4; codecs="mp4a.40.2"`, AudioChannels: 2}

	tests := []struct {
		name    string
		quality string
		format  *youtube.Format
		want    bool
	}{
		{name: "explicit audio itag", quality: "140", format: audioOnly, want: false},
		{name: "explicit video-only itag", quality: "134", format: videoOnly, want: false},
		{name: "explicit muxed itag", quality: "18", format: muxed, want: false},
		{name: "hd720 keeps composite even if muxed", quality: "hd720", format: muxed, want: true},
		{name: "hd1080 video-only", quality: "hd1080", format: videoOnly, want: true},
		{name: "default medium video-only", quality: "medium", format: videoOnly, want: true},
		{name: "default medium webm video-only", quality: "medium", format: videoOnlyWebm, want: true},
		{name: "default medium muxed stays single stream", quality: "medium", format: muxed, want: false},
		{name: "empty quality video-only", quality: "", format: videoOnly, want: true},
		{name: "1080p label video-only", quality: "1080p", format: videoOnly, want: true},
		{name: "empty quality audio-only stays single stream", quality: "", format: audioOnly, want: false},
		{name: "tiny quality audio-only stays single stream", quality: "tiny", format: audioOnly, want: false},
		{name: "nil format", quality: "medium", format: nil, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, shouldDownloadComposite(tc.quality, tc.format))
		})
	}
}

func TestCheckFFMPEG_Missing(t *testing.T) {
	t.Setenv("PATH", "")

	err := checkFFMPEG()
	require.Error(t, err)
	require.Contains(t, err.Error(), "ffmpeg")
	require.Contains(t, err.Error(), "-q <itag>")
}

func TestDownloadArg_PlaylistToStdoutFails(t *testing.T) {
	orig := outputFile
	t.Cleanup(func() { outputFile = orig })
	outputFile = "-"

	err := downloadArg("PLqAfPOrmacr963ATEroh67fbvjmTzTEx5")
	require.Error(t, err)
	require.Contains(t, err.Error(), "playlist")
}
