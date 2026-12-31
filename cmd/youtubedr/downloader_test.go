package main

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kkdai/youtube/v2"
	ytdl "github.com/kkdai/youtube/v2/downloader"
	"github.com/stretchr/testify/require"
)

func TestProxyConfigFromEnvironment(t *testing.T) {
	httpURL, err := url.Parse("http://example.com/")
	require.NoError(t, err)
	httpsURL, err := url.Parse("https://www.youtube.com/watch?v=rFejpH_tAHM")
	require.NoError(t, err)

	tests := []struct {
		name      string
		env       map[string]string
		wantHTTP  string
		wantHTTPS string
	}{
		{
			name:      "all_proxy fallback for both http and https",
			env:       map[string]string{"all_proxy": "http://127.0.0.1:17891"},
			wantHTTP:  "http://127.0.0.1:17891",
			wantHTTPS: "http://127.0.0.1:17891",
		},
		{
			name:      "HTTP_PROXY set with ALL_PROXY falls back for https",
			env:       map[string]string{"HTTP_PROXY": "http://127.0.0.1:1", "ALL_PROXY": "http://127.0.0.1:2"},
			wantHTTP:  "http://127.0.0.1:1",
			wantHTTPS: "http://127.0.0.1:2",
		},
		{
			name:      "HTTPS_PROXY set with all_proxy falls back for http",
			env:       map[string]string{"HTTPS_PROXY": "http://127.0.0.1:1", "all_proxy": "http://127.0.0.1:2"},
			wantHTTP:  "http://127.0.0.1:2",
			wantHTTPS: "http://127.0.0.1:1",
		},
		{
			name: "both HTTP_PROXY and HTTPS_PROXY win over ALL_PROXY",
			env: map[string]string{
				"HTTP_PROXY":  "http://127.0.0.1:1",
				"HTTPS_PROXY": "http://127.0.0.1:2",
				"ALL_PROXY":   "http://127.0.0.1:3",
			},
			wantHTTP:  "http://127.0.0.1:1",
			wantHTTPS: "http://127.0.0.1:2",
		},
		{
			name:      "HTTP_PROXY alone does not affect https",
			env:       map[string]string{"HTTP_PROXY": "http://127.0.0.1:1"},
			wantHTTP:  "http://127.0.0.1:1",
			wantHTTPS: "",
		},
		{
			name:      "NO_PROXY still bypasses ALL_PROXY fallback",
			env:       map[string]string{"ALL_PROXY": "http://127.0.0.1:2", "NO_PROXY": "youtube.com"},
			wantHTTP:  "http://127.0.0.1:2",
			wantHTTPS: "",
		},
	}

	proxyKeys := []string{
		"HTTP_PROXY", "http_proxy",
		"HTTPS_PROXY", "https_proxy",
		"ALL_PROXY", "all_proxy",
		"NO_PROXY", "no_proxy",
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, key := range proxyKeys {
				t.Setenv(key, "")
			}
			for key, val := range tc.env {
				t.Setenv(key, val)
			}

			proxyFunc := proxyConfigFromEnvironment().ProxyFunc()

			gotHTTP, err := proxyFunc(httpURL)
			require.NoError(t, err)
			if tc.wantHTTP == "" {
				require.Nil(t, gotHTTP)
			} else {
				require.NotNil(t, gotHTTP)
				require.Equal(t, tc.wantHTTP, gotHTTP.String())
			}

			gotHTTPS, err := proxyFunc(httpsURL)
			require.NoError(t, err)
			if tc.wantHTTPS == "" {
				require.Nil(t, gotHTTPS)
			} else {
				require.NotNil(t, gotHTTPS)
				require.Equal(t, tc.wantHTTPS, gotHTTPS.String())
			}
		})
	}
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

func TestSelectFormat_NumericItag(t *testing.T) {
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
		{ItagNo: 140, MimeType: `audio/mp4; codecs="mp4a.40.2"`, Quality: "tiny", AudioChannels: 2, AudioTrack: audioTrack("English", true)},
		{ItagNo: 140, MimeType: `audio/mp4; codecs="mp4a.40.2"`, Quality: "tiny", AudioChannels: 2, AudioTrack: audioTrack("Spanish", false)},
	}

	tests := []struct {
		name     string
		quality  string
		mimetype string
		language string
		wantItag int
		wantLang string
		wantErr  bool
	}{
		{name: "itag 140 ignores mimetype avc1", quality: "140", mimetype: "avc1", wantItag: 140, wantLang: "English"},
		{name: "itag 140 ignores mimetype and honors language", quality: "140", mimetype: "avc1", language: "Spanish", wantItag: 140, wantLang: "Spanish"},
		{name: "itag 140 selects matching language", quality: "140", language: "Spanish", wantItag: 140, wantLang: "Spanish"},
		{name: "itag 140 with missing language fails", quality: "140", language: "French", wantErr: true},
		{name: "quality label still applies mimetype", quality: "hd720", mimetype: "vp9", wantErr: true},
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
			require.Equal(t, tc.wantLang, got.LanguageDisplayName())
		})
	}
}

func TestGetDownloader_Cookies(t *testing.T) {
	origDownloader := downloader
	origCookiesPath := cookiesPath
	origLogLevel := logLevel
	t.Cleanup(func() {
		downloader = origDownloader
		cookiesPath = origCookiesPath
		logLevel = origLogLevel
	})

	t.Run("missing cookie file returns error without caching downloader", func(t *testing.T) {
		downloader = nil
		logLevel = "error"
		cookiesPath = filepath.Join(t.TempDir(), "missing.txt")

		dl, err := getDownloader()
		require.Error(t, err)
		require.Nil(t, dl)
		require.Nil(t, downloader)
	})

	t.Run("valid cookie file configures jar without mutating DefaultClient", func(t *testing.T) {
		downloader = nil
		logLevel = "error"
		origDefaultJar := http.DefaultClient.Jar

		cookieFile := filepath.Join(t.TempDir(), "cookies.txt")
		require.NoError(t, os.WriteFile(cookieFile, []byte(
			".youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\tfake-cli-login\n"+
				".youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tfake-cli-sid\n",
		), 0o600))
		cookiesPath = cookieFile

		dl, err := getDownloader()
		require.NoError(t, err)
		require.NotNil(t, dl)
		require.NotNil(t, dl.HTTPClient.Jar)
		require.Equal(t, origDefaultJar, http.DefaultClient.Jar)

		u, err := url.Parse("https://www.youtube.com/watch?v=test")
		require.NoError(t, err)
		cookies := dl.HTTPClient.Jar.Cookies(u)
		got := make(map[string]string, len(cookies))
		for _, c := range cookies {
			got[c.Name] = c.Value
		}
		require.Equal(t, map[string]string{
			"LOGIN_INFO": "fake-cli-login",
			"SAPISID":    "fake-cli-sid",
		}, got)
	})
}

func TestCLI_CookiesErrorsAndExitCode(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "youtubedr")
	build := exec.Command("go", "build", "-o", bin, ".")
	buildOut, err := build.CombinedOutput()
	require.NoError(t, err, "go build failed: %s", string(buildOut))

	t.Run("cookie file without login exits 1 without leaking values", func(t *testing.T) {
		cookieFile := filepath.Join(t.TempDir(), "no-login.txt")
		require.NoError(t, os.WriteFile(cookieFile, []byte(".youtube.com\tTRUE\t/\tTRUE\t0\tSID\tSECRET_CLI_VALUE\n"), 0o600))

		cmd := exec.Command(bin, "info", "--cookies", cookieFile, "T9lV5-wbPqw")
		out, err := cmd.CombinedOutput()
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr)
		require.Equal(t, 1, exitErr.ExitCode())
		require.Contains(t, string(out), "no YouTube login")
		require.NotContains(t, string(out), "SECRET_CLI_VALUE")
	})

	t.Run("expired cookies return ErrCookiesNotSignedIn and exit 1", func(t *testing.T) {
		cookieFile := filepath.Join(t.TempDir(), "fake-login.txt")
		require.NoError(t, os.WriteFile(cookieFile, []byte(
			".youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\tfake-login\n"+
				".youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tfake-sapisid\n",
		), 0o600))

		cmd := exec.Command(os.Args[0], "-test.run=^TestCLI_ExpiredCookiesHelper$")
		cmd.Env = append(os.Environ(),
			"YOUTUBEDR_CLI_HELPER=1",
			"YOUTUBEDR_HELPER_COOKIES="+cookieFile,
		)
		out, err := cmd.CombinedOutput()
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr)
		require.Equal(t, 1, exitErr.ExitCode())
		require.Contains(t, string(out), youtube.ErrCookiesNotSignedIn.Error())
	})
}

type cliRoundTripFunc func(*http.Request) (*http.Response, error)

func (f cliRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCLI_ExpiredCookiesHelper(t *testing.T) {
	if os.Getenv("YOUTUBEDR_CLI_HELPER") != "1" {
		return
	}
	dl := &ytdl.Downloader{}
	dl.HTTPClient = &http.Client{
		Transport: cliRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"tv-vis\"}},\"LOGGED_IN\":false});")),
			}, nil
		}),
	}
	if err := dl.SetCookiesFromFile(os.Getenv("YOUTUBEDR_HELPER_COOKIES")); err != nil {
		exitOnError(err)
	}
	downloader = dl
	rootCmd.SetArgs([]string{"info", "T9lV5-wbPqw"})
	exitOnError(rootCmd.Execute())
}
