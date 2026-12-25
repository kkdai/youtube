package main

import (
	"testing"

	"github.com/kkdai/youtube/v2"
	"github.com/stretchr/testify/require"
)

func TestProxyConfigFromEnvironment_AllProxyFallback(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "http://127.0.0.1:17891")

	cfg := proxyConfigFromEnvironment()
	require.Equal(t, "http://127.0.0.1:17891", cfg.HTTPProxy)
	require.Equal(t, "http://127.0.0.1:17891", cfg.HTTPSProxy)
}

func TestProxyConfigFromEnvironment_HTTPSProxyWins(t *testing.T) {
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("all_proxy", "http://127.0.0.1:2")

	cfg := proxyConfigFromEnvironment()
	require.Equal(t, "http://127.0.0.1:1", cfg.HTTPSProxy)
}

func TestSelectFormat_LanguageDoesNotDropVideoOnly(t *testing.T) {
	audioTrack := func(name string, isDefault bool) *struct {
		DisplayName    string `json:"displayName"`
		ID             string `json:"id"`
		AudioIsDefault bool   `json:"audioIsDefault"`
	} {
		return &struct {
			DisplayName    string `json:"displayName"`
			ID             string `json:"id"`
			AudioIsDefault bool   `json:"audioIsDefault"`
		}{DisplayName: name, AudioIsDefault: isDefault}
	}

	formats := youtube.FormatList{
		{ItagNo: 136, MimeType: `video/mp4; codecs="avc1.4d401f"`, Quality: "hd720", Width: 1280, FPS: 30},
		{ItagNo: 134, MimeType: `video/mp4; codecs="avc1.4d401e"`, Quality: "medium", Width: 640, FPS: 30},
		{ItagNo: 140, MimeType: `audio/mp4; codecs="mp4a.40.2"`, Quality: "tiny", AudioChannels: 2, AudioTrack: audioTrack("English", true)},
		{ItagNo: 141, MimeType: `audio/mp4; codecs="mp4a.40.2"`, Quality: "tiny", AudioChannels: 2, AudioTrack: audioTrack("Spanish", false)},
	}

	tests := []struct {
		name     string
		quality  string
		mimetype string
		language string
		wantItag int
		wantErr  bool
	}{
		{name: "hd720 with language keeps video-only", quality: "hd720", language: "Spanish", wantItag: 136},
		{name: "medium with language keeps video-only", quality: "medium", language: "Spanish", wantItag: 134},
		{name: "empty quality with language picks video over audio", quality: "", language: "Spanish", wantItag: 136},
		{name: "audio-only with matching language", quality: "", mimetype: "audio/mp4", language: "Spanish", wantItag: 141},
		{name: "audio-only with missing language fails", quality: "", mimetype: "audio/mp4", language: "French", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := selectFormat(formats, tc.quality, tc.mimetype, tc.language)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantItag, got.ItagNo)
		})
	}
}
