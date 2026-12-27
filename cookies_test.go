package youtube

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestParseCookies(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	futureTS := now.Add(24 * time.Hour).Unix()
	pastTS := now.Add(-24 * time.Hour).Unix()

	tests := []struct {
		name           string
		input          string
		wantCount      int
		wantNames      []string
		wantErr        bool
		wantErrLine    string
		forbidInErr    []string
		checkParsed    func(t *testing.T, got []parsedCookie)
	}{
		{
			name: "valid cookies with comments, blank lines, HttpOnly, session, expired, non-youtube",
			input: strings.Join([]string{
				"# Netscape HTTP Cookie File",
				"",
				"   # indented comment",
				fmt.Sprintf(".youtube.com\tTRUE\t/\tTRUE\t%d\tSID\tfake-sid", futureTS),
				fmt.Sprintf("#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t%d\tHSID\tfake-hsid", futureTS),
				".youtube.com\tTRUE\t/\tFALSE\t0\tSESSION_ID\tfake-session",
				fmt.Sprintf(".youtube.com\tTRUE\t/\tTRUE\t%d\tEXPIRED\tfake-expired", pastTS),
				fmt.Sprintf(".google.com\tTRUE\t/\tTRUE\t%d\tNID\tfake-google", futureTS),
				fmt.Sprintf(".notyoutube.com\tTRUE\t/\tTRUE\t%d\tEVIL\tfake-evil", futureTS),
				fmt.Sprintf("youtube.com.evil.com\tTRUE\t/\tTRUE\t%d\tEVIL2\tfake-evil2", futureTS),
				fmt.Sprintf("www.youtube.com\tFALSE\t/watch\tFALSE\t%d\tHOST_ONLY\tfake-host", futureTS),
			}, "\n"),
			wantCount: 4,
			wantNames: []string{"SID", "HSID", "SESSION_ID", "HOST_ONLY"},
			checkParsed: func(t *testing.T, got []parsedCookie) {
				require.Equal(t, "youtube.com", got[0].host)
				require.Equal(t, "youtube.com", got[0].cookie.Domain)
				require.True(t, got[0].cookie.Secure)
				require.False(t, got[0].cookie.HttpOnly)
				require.Equal(t, "/", got[0].cookie.Path)

				require.True(t, got[1].cookie.HttpOnly)
				require.True(t, got[1].cookie.Secure)

				require.True(t, got[2].cookie.Expires.IsZero(), "expiry 0 should be session cookie")
				require.False(t, got[2].cookie.Secure)

				require.Equal(t, "www.youtube.com", got[3].host)
				require.Empty(t, got[3].cookie.Domain, "include-subdomains=FALSE should be host-only")
				require.Equal(t, "/watch", got[3].cookie.Path)
			},
		},
		{
			name: "CRLF line endings",
			input: fmt.Sprintf(
				"# Netscape HTTP Cookie File\r\n\r\n.youtube.com\tTRUE\t/\tTRUE\t%d\tCRLF_COOKIE\tfake-crlf-val\r\n",
				futureTS,
			),
			wantCount: 1,
			wantNames: []string{"CRLF_COOKIE"},
			checkParsed: func(t *testing.T, got []parsedCookie) {
				require.Equal(t, "fake-crlf-val", got[0].cookie.Value)
			},
		},
		{
			name:        "short line returns line number without leaking content",
			input:       "# header\n.youtube.com\tTRUE\t/\tSECRET_SHOULD_NOT_LEAK\n",
			wantErr:     true,
			wantErrLine: "line 2",
			forbidInErr: []string{"SECRET_SHOULD_NOT_LEAK"},
		},
		{
			name:        "invalid expiry returns line number without leaking value",
			input:       "# header\n\n.youtube.com\tTRUE\t/\tTRUE\tnotanumber\tSID\tSECRET_VAL_123\n",
			wantErr:     true,
			wantErrLine: "line 3",
			forbidInErr: []string{"SECRET_VAL_123", "notanumber"},
		},
		{
			name:        "invalid include-subdomains flag returns line number without leaking value",
			input:       ".youtube.com\tMAYBE\t/\tTRUE\t0\tSID\tSECRET_VAL_456\n",
			wantErr:     true,
			wantErrLine: "line 1",
			forbidInErr: []string{"SECRET_VAL_456", "MAYBE"},
		},
		{
			name:        "invalid secure flag returns line number without leaking value",
			input:       ".youtube.com\tTRUE\t/\tYES\t0\tSID\tSECRET_VAL_789\n",
			wantErr:     true,
			wantErrLine: "line 1",
			forbidInErr: []string{"SECRET_VAL_789", "YES"},
		},
		{
			name:        "empty cookie name returns line number without leaking value",
			input:       ".youtube.com\tTRUE\t/\tTRUE\t0\t\tSECRET_VAL_000\n",
			wantErr:     true,
			wantErrLine: "line 1",
			forbidInErr: []string{"SECRET_VAL_000"},
		},
		{
			name:    "empty file returns error",
			input:   "",
			wantErr: true,
		},
		{
			name:    "comments only returns error",
			input:   "# Netscape HTTP Cookie File\n# no cookies here\n\n",
			wantErr: true,
		},
		{
			name:    "only non-youtube domains returns error",
			input:   fmt.Sprintf(".google.com\tTRUE\t/\tTRUE\t%d\tNID\tfake-val\n", futureTS),
			wantErr: true,
		},
		{
			name:    "only expired youtube cookies returns error",
			input:   fmt.Sprintf(".youtube.com\tTRUE\t/\tTRUE\t%d\tSID\tfake-val\n", pastTS),
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCookies(strings.NewReader(tc.input), now)
			if tc.wantErr {
				require.Error(t, err)
				if tc.wantErrLine != "" {
					require.Contains(t, err.Error(), tc.wantErrLine)
				}
				for _, forbidden := range tc.forbidInErr {
					require.NotContains(t, err.Error(), forbidden)
				}
				return
			}

			require.NoError(t, err)
			require.Len(t, got, tc.wantCount)
			names := make([]string, len(got))
			for i, c := range got {
				names[i] = c.cookie.Name
			}
			require.Equal(t, tc.wantNames, names)
			if tc.checkParsed != nil {
				tc.checkParsed(t, got)
			}
		})
	}
}

func TestSetCookiesFromFile_DomainSchemePathRouting(t *testing.T) {
	futureTS := time.Now().Add(24 * time.Hour).Unix()
	content := strings.Join([]string{
		"# Netscape HTTP Cookie File",
		fmt.Sprintf(".youtube.com\tTRUE\t/\tTRUE\t%d\tSEC_SUB\tfake-sec-sub", futureTS),
		fmt.Sprintf("#HttpOnly_.youtube.com\tTRUE\t/\tFALSE\t%d\tHTTP_SUB\tfake-http-sub", futureTS),
		"youtube.com\tFALSE\t/\tTRUE\t0\tAPEX_ONLY\tfake-apex",
		fmt.Sprintf(".youtube.com\tTRUE\t/watch\tTRUE\t%d\tWATCH_ONLY\tfake-watch", futureTS),
		fmt.Sprintf(".googlevideo.com\tTRUE\t/\tTRUE\t%d\tGV_IGNORED\tfake-gv", futureTS),
		fmt.Sprintf(".ytimg.com\tTRUE\t/\tTRUE\t%d\tYTIMG_IGNORED\tfake-ytimg", futureTS),
	}, "\n")

	cookieFile := filepath.Join(t.TempDir(), "cookies.txt")
	require.NoError(t, os.WriteFile(cookieFile, []byte(content), 0o600))

	var mu sync.Mutex
	seen := make(map[string]map[string]string)

	baseClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cookies := make(map[string]string)
			for _, c := range req.Cookies() {
				cookies[c.Name] = c.Value
			}
			mu.Lock()
			seen[req.URL.String()] = cookies
			mu.Unlock()
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("ok")),
				Header:     make(http.Header),
			}, nil
		}),
	}

	c := &Client{HTTPClient: baseClient}
	require.NoError(t, c.SetCookiesFromFile(cookieFile))

	urls := []string{
		"https://www.youtube.com/watch?v=test",
		"https://www.youtube.com/feed",
		"https://youtube.com/",
		"http://www.youtube.com/watch?v=test",
		"https://rr1---sn.googlevideo.com/videoplayback",
		"https://i.ytimg.com/vi/test/default.jpg",
	}

	for _, rawURL := range urls {
		req, err := http.NewRequest(http.MethodGet, rawURL, nil)
		require.NoError(t, err)
		resp, err := c.HTTPClient.Do(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
	}

	require.Equal(t, map[string]string{
		"SEC_SUB":    "fake-sec-sub",
		"HTTP_SUB":   "fake-http-sub",
		"WATCH_ONLY": "fake-watch",
	}, seen["https://www.youtube.com/watch?v=test"])

	require.Equal(t, map[string]string{
		"SEC_SUB":  "fake-sec-sub",
		"HTTP_SUB": "fake-http-sub",
	}, seen["https://www.youtube.com/feed"])

	require.Equal(t, map[string]string{
		"SEC_SUB":   "fake-sec-sub",
		"HTTP_SUB":  "fake-http-sub",
		"APEX_ONLY": "fake-apex",
	}, seen["https://youtube.com/"])

	require.Equal(t, map[string]string{
		"HTTP_SUB": "fake-http-sub",
	}, seen["http://www.youtube.com/watch?v=test"], "Secure cookies must not be sent over plain HTTP")

	require.Empty(t, seen["https://rr1---sn.googlevideo.com/videoplayback"])
	require.Empty(t, seen["https://i.ytimg.com/vi/test/default.jpg"])
}

func TestSetCookiesFromFile_ClientIsolation(t *testing.T) {
	cookieFile := filepath.Join(t.TempDir(), "cookies.txt")
	require.NoError(t, os.WriteFile(cookieFile, []byte(".youtube.com\tTRUE\t/\tTRUE\t0\tSID\tfake-sid\n"), 0o600))

	t.Run("nil HTTPClient does not mutate http.DefaultClient", func(t *testing.T) {
		origDefaultJar := http.DefaultClient.Jar
		c := &Client{}
		require.NoError(t, c.SetCookiesFromFile(cookieFile))
		require.NotNil(t, c.HTTPClient)
		require.NotNil(t, c.HTTPClient.Jar)
		require.NotSame(t, http.DefaultClient, c.HTTPClient)
		require.Equal(t, origDefaultJar, http.DefaultClient.Jar)
	})

	t.Run("non-nil HTTPClient is copied without mutating original", func(t *testing.T) {
		customTransport := &http.Transport{}
		orig := &http.Client{
			Transport: customTransport,
			Timeout:   15 * time.Second,
		}
		c := &Client{HTTPClient: orig}
		require.NoError(t, c.SetCookiesFromFile(cookieFile))
		require.Nil(t, orig.Jar)
		require.NotSame(t, orig, c.HTTPClient)
		require.NotNil(t, c.HTTPClient.Jar)
		require.Same(t, customTransport, c.HTTPClient.Transport)
		require.Equal(t, 15*time.Second, c.HTTPClient.Timeout)
	})

	t.Run("error leaves Client unchanged", func(t *testing.T) {
		cNil := &Client{}
		require.Error(t, cNil.SetCookiesFromFile(filepath.Join(t.TempDir(), "missing.txt")))
		require.Nil(t, cNil.HTTPClient)

		orig := &http.Client{Timeout: 5 * time.Second}
		cNonNil := &Client{HTTPClient: orig}
		require.Error(t, cNonNil.SetCookiesFromFile(filepath.Join(t.TempDir(), "missing.txt")))
		require.Same(t, orig, cNonNil.HTTPClient)
		require.Nil(t, orig.Jar)
	})
}

func TestSetCookiesFromFile_ConcurrentRequests(t *testing.T) {
	cookieFile := filepath.Join(t.TempDir(), "cookies.txt")
	require.NoError(t, os.WriteFile(cookieFile, []byte(".youtube.com\tTRUE\t/\tTRUE\t0\tSID\tfake-concurrent\n"), 0o600))

	c := &Client{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				header := make(http.Header)
				header.Add("Set-Cookie", "YSC=fake-response-cookie; Domain=.youtube.com; Path=/; Secure")
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("ok")),
					Header:     header,
				}, nil
			}),
		},
	}
	require.NoError(t, c.SetCookiesFromFile(cookieFile))

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				req, err := http.NewRequest(http.MethodGet, "https://www.youtube.com/watch?v=test", nil)
				if err != nil {
					errs <- err
					return
				}
				resp, err := c.HTTPClient.Do(req)
				if err != nil {
					errs <- err
					return
				}
				if err := resp.Body.Close(); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}
