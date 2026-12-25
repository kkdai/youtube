package main

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/kkdai/youtube/v2"
)

func TestWriteCaptions(t *testing.T) {
	tests := []struct {
		name       string
		format     string
		transcript youtube.VideoTranscript
		want       string
		wantErr    bool
	}{
		{
			name:   "srt basic and over one hour",
			format: captionFormatSRT,
			transcript: youtube.VideoTranscript{
				{StartMs: 0, Duration: 3690, Text: "Hello world"},
				{StartMs: 3661500, Duration: 2500, Text: "After one hour"},
			},
			want: "1\n00:00:00,000 --> 00:00:03,690\nHello world\n\n" +
				"2\n01:01:01,500 --> 01:01:04,000\nAfter one hour\n\n",
		},
		{
			name:   "vtt basic and over one hour",
			format: captionFormatVTT,
			transcript: youtube.VideoTranscript{
				{StartMs: 500, Duration: 1500, Text: "First line"},
				{StartMs: 3723005, Duration: 1000, Text: "Over an hour"},
			},
			want: "WEBVTT\n\n" +
				"00:00:00.500 --> 00:00:02.000\nFirst line\n\n" +
				"01:02:03.005 --> 01:02:04.005\nOver an hour\n\n",
		},
		{
			name:   "multiline text collapses blank lines",
			format: captionFormatSRT,
			transcript: youtube.VideoTranscript{
				{StartMs: 0, Duration: 2000, Text: "  Line one\r\n\r\n  Line two  \n"},
			},
			want: "1\n00:00:00,000 --> 00:00:02,000\nLine one\nLine two\n\n",
		},
		{
			name:       "empty transcript srt",
			format:     captionFormatSRT,
			transcript: nil,
			want:       "",
		},
		{
			name:       "empty transcript vtt",
			format:     captionFormatVTT,
			transcript: youtube.VideoTranscript{},
			want:       "WEBVTT\n\n",
		},
		{
			name:   "empty text segment skipped",
			format: captionFormatSRT,
			transcript: youtube.VideoTranscript{
				{StartMs: 0, Duration: 1000, Text: "   \n\t  "},
				{StartMs: 1000, Duration: 1500, Text: "Actual cue"},
			},
			want: "1\n00:00:01,000 --> 00:00:02,500\nActual cue\n\n",
		},
		{
			name:   "asr overlapping timestamps clamped to next start",
			format: captionFormatSRT,
			transcript: youtube.VideoTranscript{
				{StartMs: 0, Duration: 4280, Text: "First rolling line"},
				{StartMs: 1600, Duration: 5080, Text: "Second rolling line"},
				{StartMs: 4280, Duration: 4000, Text: "Third rolling line"},
			},
			want: "1\n00:00:00,000 --> 00:00:01,600\nFirst rolling line\n\n" +
				"2\n00:00:01,600 --> 00:00:04,280\nSecond rolling line\n\n" +
				"3\n00:00:04,280 --> 00:00:08,280\nThird rolling line\n\n",
		},
		{
			name:   "asr overlapping timestamps clamped in vtt",
			format: captionFormatVTT,
			transcript: youtube.VideoTranscript{
				{StartMs: 0, Duration: 4280, Text: "First"},
				{StartMs: 1600, Duration: 5080, Text: "Second"},
			},
			want: "WEBVTT\n\n" +
				"00:00:00.000 --> 00:00:01.600\nFirst\n\n" +
				"00:00:01.600 --> 00:00:06.680\nSecond\n\n",
		},
		{
			name:   "txt format",
			format: captionFormatTXT,
			transcript: youtube.VideoTranscript{
				{StartMs: 0, Duration: 1000, Text: "Line 1"},
				{StartMs: 1000, Duration: 1000, Text: "Line 2a\nLine 2b"},
			},
			want: "Line 1\nLine 2a\nLine 2b\n",
		},
		{
			name:    "invalid format",
			format:  "ass",
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			err := writeCaptions(&buf, tc.transcript, tc.format)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, buf.String())
		})
	}
}

func TestEnsureCaptionLanguage(t *testing.T) {
	tracks := []youtube.CaptionTrack{
		{LanguageCode: "en", Kind: "asr"},
		{LanguageCode: "en"},
		{LanguageCode: "ja"},
	}

	require.NoError(t, ensureCaptionLanguage(tracks, "en"))
	require.NoError(t, ensureCaptionLanguage(tracks, "ja"))

	err := ensureCaptionLanguage(tracks, "fr")
	require.Error(t, err)
	require.Contains(t, err.Error(), "en, ja")

	err = ensureCaptionLanguage(nil, "en")
	require.Error(t, err)
	require.Contains(t, err.Error(), "no captions available")
}

func TestWriteCaptionTrackList(t *testing.T) {
	var buf bytes.Buffer
	err := writeCaptionTrackList(&buf, []youtube.CaptionTrack{
		{LanguageCode: "en", Kind: "asr"},
		{LanguageCode: "ja", Kind: ""},
	})
	require.NoError(t, err)
	out := buf.String()
	require.Contains(t, out, "LANGUAGE")
	require.Contains(t, out, "AUTO")
	require.Contains(t, out, "en")
	require.Contains(t, out, "yes")
	require.Contains(t, out, "ja")
	require.Contains(t, out, "no")
}

func TestCaptionOutputPath(t *testing.T) {
	got := captionOutputPath("AI: Deep Dive?", "en", "srt", "", "/tmp/out")
	require.Equal(t, filepath.Join("/tmp/out", "AI Deep Dive.en.srt"), got)

	got = captionOutputPath("Ignored", "en", "vtt", "custom.vtt", "/tmp/out")
	require.Equal(t, filepath.Join("/tmp/out", "custom.vtt"), got)
}
