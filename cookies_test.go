package youtube

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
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
		name        string
		input       string
		wantCount   int
		wantNames   []string
		wantErr     bool
		wantErrLine string
		forbidInErr []string
		checkParsed func(t *testing.T, got []parsedCookie)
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
		fmt.Sprintf(".youtube.com\tTRUE\t/\tTRUE\t%d\tLOGIN_INFO\tfake-login", futureTS),
		fmt.Sprintf(".youtube.com\tTRUE\t/\tTRUE\t%d\tSAPISID\tfake-sapisid", futureTS),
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
		"LOGIN_INFO": "fake-login",
		"SAPISID":    "fake-sapisid",
		"SEC_SUB":    "fake-sec-sub",
		"HTTP_SUB":   "fake-http-sub",
		"WATCH_ONLY": "fake-watch",
	}, seen["https://www.youtube.com/watch?v=test"])

	require.Equal(t, map[string]string{
		"LOGIN_INFO": "fake-login",
		"SAPISID":    "fake-sapisid",
		"SEC_SUB":    "fake-sec-sub",
		"HTTP_SUB":   "fake-http-sub",
	}, seen["https://www.youtube.com/feed"])

	require.Equal(t, map[string]string{
		"LOGIN_INFO": "fake-login",
		"SAPISID":    "fake-sapisid",
		"SEC_SUB":    "fake-sec-sub",
		"HTTP_SUB":   "fake-http-sub",
		"APEX_ONLY":  "fake-apex",
	}, seen["https://youtube.com/"])

	require.Equal(t, map[string]string{
		"HTTP_SUB": "fake-http-sub",
	}, seen["http://www.youtube.com/watch?v=test"], "Secure cookies must not be sent over plain HTTP")

	require.Empty(t, seen["https://rr1---sn.googlevideo.com/videoplayback"])
	require.Empty(t, seen["https://i.ytimg.com/vi/test/default.jpg"])
}

func TestSetCookiesFromFile_ClientIsolation(t *testing.T) {
	cookieFile := filepath.Join(t.TempDir(), "cookies.txt")
	require.NoError(t, os.WriteFile(cookieFile, []byte(
		".youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\tfake-login\n"+
			".youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tfake-sid\n",
	), 0o600))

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
	require.NoError(t, os.WriteFile(cookieFile, []byte(
		".youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\tfake-login\n"+
			".youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tfake-concurrent\n",
	), 0o600))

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

func writeTestCookieFile(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cookies.txt")
	content := "# Netscape HTTP Cookie File\n" + strings.Join(lines, "\n") + "\n"
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func assertNoAuthHeaders(t *testing.T, h http.Header) {
	t.Helper()
	for _, name := range []string{
		"Authorization",
		"X-Origin",
		"X-Goog-AuthUser",
		"X-Goog-PageId",
		"X-Youtube-Bootstrap-Logged-In",
	} {
		require.Empty(t, h.Get(name), "unexpected auth header %s", name)
	}
}

func TestMakeSIDAuthorization_KnownAnswer(t *testing.T) {
	// Expected constants independently computed with yt-dlp's _make_sid_authorization in Python.
	const (
		ts     int64 = 1700000000
		origin       = "https://www.youtube.com"
		userID       = "fake-user-session-id"
	)

	require.Equal(t,
		"SAPISIDHASH 1700000000_24a5efe5d52250493015d619de863014916e8afc",
		makeSIDAuthorization("SAPISIDHASH", "fake-sapisid-value", origin, "", ts),
	)
	require.Equal(t,
		"SAPISIDHASH 1700000000_2ca2f0ab52f02b3a487eb3fb59e7a5647a961105_u",
		makeSIDAuthorization("SAPISIDHASH", "fake-sapisid-value", origin, userID, ts),
	)
	require.Equal(t,
		"SAPISID1PHASH 1700000000_3341c5f3dc1a9215c13bebc06f3ab629f5d08fb6",
		makeSIDAuthorization("SAPISID1PHASH", "fake-1papisid-value", origin, "", ts),
	)
	require.Equal(t,
		"SAPISID1PHASH 1700000000_af045156c1999cf8539f9b810a950d2dea4a433c_u",
		makeSIDAuthorization("SAPISID1PHASH", "fake-1papisid-value", origin, userID, ts),
	)
	require.Equal(t,
		"SAPISID3PHASH 1700000000_bfd3a7322668778122e1da978dde419d282e5311",
		makeSIDAuthorization("SAPISID3PHASH", "fake-3papisid-value", origin, "", ts),
	)
	require.Equal(t,
		"SAPISID3PHASH 1700000000_63dbcb273c7bb222d5a65a3587f964f49e3cc97c_u",
		makeSIDAuthorization("SAPISID3PHASH", "fake-3papisid-value", origin, userID, ts),
	)

	fixedTime := time.Unix(ts, 0)

	t.Run("all three schemes", func(t *testing.T) {
		jar, err := cookiejar.New(nil)
		require.NoError(t, err)
		jar.SetCookies(youtubeOriginURL, []*http.Cookie{
			{Name: "SAPISID", Value: "fake-sapisid-value", Path: "/", Secure: true},
			{Name: "__Secure-1PAPISID", Value: "fake-1papisid-value", Path: "/", Secure: true},
			{Name: "__Secure-3PAPISID", Value: "fake-3papisid-value", Path: "/", Secure: true},
		})
		got := sidAuthorizationHeader(jar, origin, userID, fixedTime)
		require.Equal(t, strings.Join([]string{
			"SAPISIDHASH 1700000000_2ca2f0ab52f02b3a487eb3fb59e7a5647a961105_u",
			"SAPISID1PHASH 1700000000_af045156c1999cf8539f9b810a950d2dea4a433c_u",
			"SAPISID3PHASH 1700000000_63dbcb273c7bb222d5a65a3587f964f49e3cc97c_u",
		}, " "), got)
	})

	t.Run("SAPISID falls back to __Secure-3PAPISID", func(t *testing.T) {
		jar, err := cookiejar.New(nil)
		require.NoError(t, err)
		jar.SetCookies(youtubeOriginURL, []*http.Cookie{
			{Name: "__Secure-3PAPISID", Value: "fake-3papisid-value", Path: "/", Secure: true},
		})
		got := sidAuthorizationHeader(jar, origin, "", fixedTime)
		require.Equal(t, strings.Join([]string{
			"SAPISIDHASH 1700000000_bfd3a7322668778122e1da978dde419d282e5311",
			"SAPISID3PHASH 1700000000_bfd3a7322668778122e1da978dde419d282e5311",
		}, " "), got)
	})
}

func TestSetCookiesFromFile_LoginValidationAndState(t *testing.T) {
	tests := []struct {
		name        string
		lines       []string
		wantInErr   []string
		forbidInErr []string
	}{
		{
			name:        "missing LOGIN_INFO",
			lines:       []string{".youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tSECRET_SAPISID_1"},
			wantInErr:   []string{"no YouTube login", "LOGIN_INFO"},
			forbidInErr: []string{"SECRET_SAPISID_1"},
		},
		{
			name:        "missing all APISID cookies",
			lines:       []string{".youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\tSECRET_LOGIN_1"},
			wantInErr:   []string{"no YouTube login", "SAPISID"},
			forbidInErr: []string{"SECRET_LOGIN_1"},
		},
		{
			name: "cookies not sent to https://www.youtube.com/",
			lines: []string{
				"music.youtube.com\tFALSE\t/\tTRUE\t0\tLOGIN_INFO\tSECRET_MUSIC_LOGIN",
				".youtube.com\tTRUE\t/watch\tTRUE\t0\tSAPISID\tSECRET_WATCH_SAPISID",
			},
			wantInErr:   []string{"no YouTube login"},
			forbidInErr: []string{"SECRET_MUSIC_LOGIN", "SECRET_WATCH_SAPISID"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTestCookieFile(t, tc.lines...)
			origHTTP := &http.Client{Timeout: 7 * time.Second}
			origUpdated := time.Unix(1700000000, 0)
			c := &Client{
				HTTPClient: origHTTP,
				client:     &WebClient,
				visitorId:  visitorIdCache{value: "old-visitor", updated: origUpdated},
			}

			err := c.SetCookiesFromFile(path)
			require.Error(t, err)
			for _, want := range tc.wantInErr {
				require.Contains(t, err.Error(), want)
			}
			for _, forbid := range tc.forbidInErr {
				require.NotContains(t, err.Error(), forbid)
			}
			require.Same(t, origHTTP, c.HTTPClient)
			require.Same(t, &WebClient, c.client)
			require.False(t, c.signedIn)
			require.Equal(t, "old-visitor", c.visitorId.value)
			require.Equal(t, origUpdated, c.visitorId.updated)
		})
	}

	t.Run("success switches to TVClient and resets cached visitor and session", func(t *testing.T) {
		path := writeTestCookieFile(t,
			".youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\tfake-login",
			".youtube.com\tTRUE\t/\tTRUE\t0\t__Secure-1PAPISID\tfake-1p",
		)
		c := &Client{
			client:    &VisionOSClient,
			visitorId: visitorIdCache{value: "stale-visitor", updated: time.Now()},
			session:   tvSession{loggedIn: true, userSessionID: "stale-user"},
		}

		require.NoError(t, c.SetCookiesFromFile(path))
		require.Same(t, &TVClient, c.client)
		require.True(t, c.signedIn)
		require.Empty(t, c.visitorId.value)
		require.True(t, c.visitorId.updated.IsZero())
		require.Equal(t, tvSession{}, c.session)
	})

	t.Run("user-supplied HTTPClient with Jar does not enable signed-in mode", func(t *testing.T) {
		jar, err := cookiejar.New(nil)
		require.NoError(t, err)
		jar.SetCookies(youtubeOriginURL, []*http.Cookie{
			{Name: "LOGIN_INFO", Value: "fake-login", Path: "/", Secure: true},
			{Name: "SAPISID", Value: "fake-sapisid", Path: "/", Secure: true},
		})

		var postReq *http.Request
		c := &Client{
			client: &TVClient,
			HTTPClient: &http.Client{
				Jar: jar,
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					if req.URL.Path == "/tv" {
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"anon-tv\"}},\"LOGGED_IN\":false});")),
						}, nil
					}
					postReq = req.Clone(context.Background())
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(`{}`)),
					}, nil
				}),
			},
		}

		_, err = c.httpPostBodyBytes(context.Background(), "https://www.youtube.com/youtubei/v1/player", map[string]any{})
		require.NoError(t, err)
		require.NotNil(t, postReq)
		require.Equal(t, "7", postReq.Header.Get("X-Youtube-Client-Name"))
		require.Equal(t, "https://youtube.com", postReq.Header.Get("Origin"))
		assertNoAuthHeaders(t, postReq.Header)
	})
}

func TestSignedIn_HeadersSecondaryChannelAndClientCopy(t *testing.T) {
	fixedTime := time.Unix(1700000000, 0)
	cookieFile := writeTestCookieFile(t,
		".youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\tfake-login",
		".youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tfake-sapisid-value",
		".youtube.com\tTRUE\t/\tTRUE\t0\t__Secure-1PAPISID\tfake-1papisid-value",
		".youtube.com\tTRUE\t/\tTRUE\t0\t__Secure-3PAPISID\tfake-3papisid-value",
	)

	tests := []struct {
		name         string
		ytcfg        string
		wantAuth     string
		wantAuthUser string
		wantPageID   string
	}{
		{
			name:  "secondary channel DATASYNC_ID with string SESSION_INDEX",
			ytcfg: `{"INNERTUBE_CONTEXT":{"client":{"visitorData":"tv-vis"}},"LOGGED_IN":true,"SESSION_INDEX":"2","DATASYNC_ID":"delegated-chan||fake-user-session-id"}`,
			wantAuth: strings.Join([]string{
				"SAPISIDHASH 1700000000_2ca2f0ab52f02b3a487eb3fb59e7a5647a961105_u",
				"SAPISID1PHASH 1700000000_af045156c1999cf8539f9b810a950d2dea4a433c_u",
				"SAPISID3PHASH 1700000000_63dbcb273c7bb222d5a65a3587f964f49e3cc97c_u",
			}, " "),
			wantAuthUser: "2",
			wantPageID:   "delegated-chan",
		},
		{
			name:  "secondary channel DATASYNC_ID defaults AuthUser to 0 when SESSION_INDEX absent",
			ytcfg: `{"INNERTUBE_CONTEXT":{"client":{"visitorData":"tv-vis"}},"LOGGED_IN":true,"DATASYNC_ID":"delegated-chan||fake-user-session-id"}`,
			wantAuth: strings.Join([]string{
				"SAPISIDHASH 1700000000_2ca2f0ab52f02b3a487eb3fb59e7a5647a961105_u",
				"SAPISID1PHASH 1700000000_af045156c1999cf8539f9b810a950d2dea4a433c_u",
				"SAPISID3PHASH 1700000000_63dbcb273c7bb222d5a65a3587f964f49e3cc97c_u",
			}, " "),
			wantAuthUser: "0",
			wantPageID:   "delegated-chan",
		},
		{
			name:  "primary channel DATASYNC_ID without delegated id",
			ytcfg: `{"INNERTUBE_CONTEXT":{"client":{"visitorData":"tv-vis"}},"LOGGED_IN":true,"SESSION_INDEX":0,"DATASYNC_ID":"fake-user-session-id||"}`,
			wantAuth: strings.Join([]string{
				"SAPISIDHASH 1700000000_2ca2f0ab52f02b3a487eb3fb59e7a5647a961105_u",
				"SAPISID1PHASH 1700000000_af045156c1999cf8539f9b810a950d2dea4a433c_u",
				"SAPISID3PHASH 1700000000_63dbcb273c7bb222d5a65a3587f964f49e3cc97c_u",
			}, " "),
			wantAuthUser: "0",
			wantPageID:   "",
		},
		{
			name:  "no user session id omits u suffix",
			ytcfg: `{"INNERTUBE_CONTEXT":{"client":{"visitorData":"tv-vis"}},"LOGGED_IN":true}`,
			wantAuth: strings.Join([]string{
				"SAPISIDHASH 1700000000_24a5efe5d52250493015d619de863014916e8afc",
				"SAPISID1PHASH 1700000000_3341c5f3dc1a9215c13bebc06f3ab629f5d08fb6",
				"SAPISID3PHASH 1700000000_bfd3a7322668778122e1da978dde419d282e5311",
			}, " "),
			wantAuthUser: "",
			wantPageID:   "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var tvCalls int
			var postHeaders []http.Header

			c := &Client{
				nowFunc: func() time.Time { return fixedTime },
				HTTPClient: &http.Client{
					Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						if req.URL.Path == "/tv" {
							tvCalls++
							assertNoAuthHeaders(t, req.Header)
							require.Equal(t, "https://youtube.com", req.Header.Get("Origin"))
							return &http.Response{
								StatusCode: http.StatusOK,
								Header:     make(http.Header),
								Body:       io.NopCloser(strings.NewReader("\nytcfg.set(" + tc.ytcfg + ");")),
							}, nil
						}
						postHeaders = append(postHeaders, req.Header.Clone())
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader(`{}`)),
						}, nil
					}),
				},
			}
			require.NoError(t, c.SetCookiesFromFile(cookieFile))

			_, err := c.httpPostBodyBytes(context.Background(), "https://www.youtube.com/youtubei/v1/player", map[string]any{})
			require.NoError(t, err)

			// Client copy (*c) must reuse cached session and keep working.
			cp := *c
			_, err = cp.httpPostBodyBytes(context.Background(), "https://www.youtube.com/youtubei/v1/player", map[string]any{})
			require.NoError(t, err)

			require.Equal(t, 1, tvCalls, "session and visitor ID should be fetched in one /tv request and cached")
			require.Len(t, postHeaders, 2)
			for _, h := range postHeaders {
				require.Equal(t, "7", h.Get("X-Youtube-Client-Name"))
				require.Equal(t, "https://www.youtube.com", h.Get("Origin"))
				require.Equal(t, "https://www.youtube.com", h.Get("X-Origin"))
				require.Equal(t, tc.wantAuth, h.Get("Authorization"))
				require.Equal(t, tc.wantAuthUser, h.Get("X-Goog-AuthUser"))
				require.Equal(t, tc.wantPageID, h.Get("X-Goog-PageId"))
				require.Equal(t, "true", h.Get("X-Youtube-Bootstrap-Logged-In"))
				require.Equal(t, "tv-vis", h.Get("X-Goog-Visitor-Id"))
			}
		})
	}
}

func TestSignedIn_LoggedInFalseReturnsSentinel(t *testing.T) {
	cookieFile := writeTestCookieFile(t,
		".youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\tfake-login",
		".youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tfake-sapisid",
	)

	cases := []struct {
		name         string
		body         string
		wantSentinel bool
	}{
		{name: "LOGGED_IN false", body: "\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"tv-vis\"}},\"LOGGED_IN\":false});", wantSentinel: true},
		{name: "LOGGED_IN absent", body: "\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"tv-vis\"}}});"},
		{name: "no ytcfg", body: "<html>no config</html>"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var postCalled bool
			c := &Client{
				HTTPClient: &http.Client{
					Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
						if req.URL.Path == "/tv" {
							return &http.Response{
								StatusCode: http.StatusOK,
								Header:     make(http.Header),
								Body:       io.NopCloser(strings.NewReader(tc.body)),
							}, nil
						}
						postCalled = true
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader(`{}`)),
						}, nil
					}),
				},
			}
			require.NoError(t, c.SetCookiesFromFile(cookieFile))

			_, err := c.GetVideo("T9lV5-wbPqw")
			if tc.wantSentinel {
				require.ErrorIs(t, err, ErrCookiesNotSignedIn)
			} else {
				require.Error(t, err)
				require.NotErrorIs(t, err, ErrCookiesNotSignedIn)
				require.Contains(t, err.Error(), "unable to read the sign-in state from YouTube")
			}
			require.False(t, postCalled, "must never continue anonymously when LOGGED_IN is not true")
		})
	}
}

func TestSignedIn_RotatedCookieUsedOnNextRequest(t *testing.T) {
	fixedTime := time.Unix(1700000000, 0)
	cookieFile := writeTestCookieFile(t,
		".youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\tfake-login",
		".youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tinitial-sid",
	)

	var auths []string
	c := &Client{
		nowFunc: func() time.Time { return fixedTime },
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/tv" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"tv-vis\"}},\"LOGGED_IN\":true});")),
					}, nil
				}
				auths = append(auths, req.Header.Get("Authorization"))
				hdr := make(http.Header)
				if len(auths) == 1 {
					hdr.Add("Set-Cookie", "SAPISID=fake-sapisid-value; Domain=.youtube.com; Path=/; Secure")
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     hdr,
					Body:       io.NopCloser(strings.NewReader(`{}`)),
				}, nil
			}),
		},
	}
	require.NoError(t, c.SetCookiesFromFile(cookieFile))

	_, err := c.httpPostBodyBytes(context.Background(), "https://www.youtube.com/youtubei/v1/player", map[string]any{})
	require.NoError(t, err)
	_, err = c.httpPostBodyBytes(context.Background(), "https://www.youtube.com/youtubei/v1/player", map[string]any{})
	require.NoError(t, err)

	require.Len(t, auths, 2)
	require.NotEqual(t, auths[0], auths[1])
	require.Equal(t, "SAPISIDHASH 1700000000_24a5efe5d52250493015d619de863014916e8afc", auths[1])
}

func TestSignedIn_NoHeaderLeakToOtherHostsOrClients(t *testing.T) {
	fixedTime := time.Unix(1700000000, 0)
	cookieFile := writeTestCookieFile(t,
		".youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\tfake-login",
		".youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tfake-sapisid-value",
	)

	t.Run("googlevideo and i.ytimg never receive auth headers", func(t *testing.T) {
		var seen []http.Header
		c := &Client{
			nowFunc: func() time.Time { return fixedTime },
			HTTPClient: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					seen = append(seen, req.Header.Clone())
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader("data")),
					}, nil
				}),
			},
		}
		require.NoError(t, c.SetCookiesFromFile(cookieFile))

		for _, u := range []string{
			"https://rr1---sn.googlevideo.com/videoplayback?id=1",
			"https://i.ytimg.com/vi/T9lV5-wbPqw/default.jpg",
		} {
			_, err := c.httpGetBodyBytes(context.Background(), u)
			require.NoError(t, err)
		}
		require.Len(t, seen, 2)
		for _, h := range seen {
			assertNoAuthHeaders(t, h)
			require.Equal(t, "https://youtube.com", h.Get("Origin"))
		}
	})

	t.Run("redirects to another host or http strip all auth headers", func(t *testing.T) {
		for _, target := range []string{
			"https://other.example.com/land",
			"https://rr1---sn.googlevideo.com/land",
			"http://www.youtube.com/land",
		} {
			t.Run(target, func(t *testing.T) {
				var landedHeader http.Header
				c := &Client{
					nowFunc: func() time.Time { return fixedTime },
					HTTPClient: &http.Client{
						Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
							if req.URL.Path == "/tv" {
								return &http.Response{
									StatusCode: http.StatusOK,
									Header:     make(http.Header),
									Body:       io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"tv-vis\"}},\"LOGGED_IN\":true,\"SESSION_INDEX\":\"1\",\"DATASYNC_ID\":\"del||usr\"});")),
								}, nil
							}
							if req.URL.Path == "/youtubei/v1/player" {
								require.NotEmpty(t, req.Header.Get("Authorization"))
								hdr := make(http.Header)
								hdr.Set("Location", target)
								return &http.Response{
									StatusCode: http.StatusFound,
									Header:     hdr,
									Body:       io.NopCloser(strings.NewReader("")),
								}, nil
							}
							landedHeader = req.Header.Clone()
							return &http.Response{
								StatusCode: http.StatusOK,
								Header:     make(http.Header),
								Body:       io.NopCloser(strings.NewReader("ok")),
							}, nil
						}),
					},
				}
				require.NoError(t, c.SetCookiesFromFile(cookieFile))

				_, err := c.httpPostBodyBytes(context.Background(), "https://www.youtube.com/youtubei/v1/player", map[string]any{})
				require.NoError(t, err)
				require.NotNil(t, landedHeader)
				assertNoAuthHeaders(t, landedHeader)
			})
		}
	})

	t.Run("GetPlaylist uses Android without auth headers and keeps TVClient signed in", func(t *testing.T) {
		var browseHeader http.Header
		var playerHeader http.Header
		c := &Client{
			nowFunc: func() time.Time { return fixedTime },
			HTTPClient: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					switch req.URL.Path {
					case "", "/":
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"android-vis\"}}});")),
						}, nil
					case "/tv":
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"tv-vis\"}},\"LOGGED_IN\":true,\"SESSION_INDEX\":\"0\",\"DATASYNC_ID\":\"usr||\"});")),
						}, nil
					case "/youtubei/v1/browse":
						browseHeader = req.Header.Clone()
						body := `{"metadata":{"playlistHeaderRenderer":{"title":"Signed-In Playlist"}},"contents":{"singleColumnBrowseResultsRenderer":{"tabs":[{"tabRenderer":{"content":{"sectionListRenderer":{"contents":[{"playlistVideoListRenderer":{"contents":[{"playlistVideoRenderer":{"videoId":"T9lV5-wbPqw"}}]}}]}}}}]}}}`
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader(body)),
						}, nil
					case "/youtubei/v1/player":
						playerHeader = req.Header.Clone()
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader(`{}`)),
						}, nil
					default:
						t.Fatalf("unexpected request: %s", req.URL)
						return nil, nil
					}
				}),
			},
		}
		require.NoError(t, c.SetCookiesFromFile(cookieFile))

		pl, err := c.GetPlaylist("PL59FEE129ADFF2B12")
		require.NoError(t, err)
		require.Equal(t, "Signed-In Playlist", pl.Title)
		require.Len(t, pl.Videos, 1)
		require.Equal(t, "3", browseHeader.Get("X-Youtube-Client-Name"))
		require.Equal(t, "https://youtube.com", browseHeader.Get("Origin"))
		assertNoAuthHeaders(t, browseHeader)

		// Subsequent player request on the same client must still fetch /tv and send auth headers.
		_, err = c.httpPostBodyBytes(context.Background(), "https://www.youtube.com/youtubei/v1/player", map[string]any{})
		require.NoError(t, err)
		require.Equal(t, "7", playerHeader.Get("X-Youtube-Client-Name"))
		require.NotEmpty(t, playerHeader.Get("Authorization"))
	})

	t.Run("Embedded fallback and VisionOS watch page do not send auth headers", func(t *testing.T) {
		var embedPageHeader http.Header
		var watchHeader http.Header
		var embeddedHeader http.Header
		var playerCalls int

		c := &Client{
			nowFunc: func() time.Time { return fixedTime },
			HTTPClient: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					switch {
					case req.URL.Path == "/tv":
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"tv-vis\"}},\"LOGGED_IN\":true,\"SESSION_INDEX\":\"0\"});")),
						}, nil
					case strings.HasPrefix(req.URL.Path, "/embed/"):
						embedPageHeader = req.Header.Clone()
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader(`<html><script src="/s/player/abc12345/en_US/base.js"></script></html>`)),
						}, nil
					case req.URL.Path == "/watch":
						watchHeader = req.Header.Clone()
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader(`<html></html>`)),
						}, nil
					case strings.HasSuffix(req.URL.Path, "base.js"):
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader(`var x={signatureTimestamp:20000};`)),
						}, nil
					case req.URL.Path == "/youtubei/v1/player":
						playerCalls++
						if playerCalls == 1 {
							require.Equal(t, "7", req.Header.Get("X-Youtube-Client-Name"))
							require.NotEmpty(t, req.Header.Get("Authorization"))
							return &http.Response{
								StatusCode: http.StatusOK,
								Header:     make(http.Header),
								Body:       io.NopCloser(strings.NewReader(`{"playabilityStatus":{"status":"LOGIN_REQUIRED","reason":"Sign in to confirm your age"}}`)),
							}, nil
						}
						embeddedHeader = req.Header.Clone()
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     make(http.Header),
							Body:       io.NopCloser(strings.NewReader(`{"playabilityStatus":{"status":"OK"},"streamingData":{"adaptiveFormats":[{"itag":140,"mimeType":"audio/mp4","url":"https://example.com/audio"}]}}`)),
						}, nil
					default:
						t.Fatalf("unexpected request: %s", req.URL)
						return nil, nil
					}
				}),
			},
		}
		require.NoError(t, c.SetCookiesFromFile(cookieFile))

		video, err := c.GetVideo("T9lV5-wbPqw")
		require.NoError(t, err)
		require.Len(t, video.Formats, 1)

		_, err = c.fetchWatchPage(context.Background(), "T9lV5-wbPqw")
		require.NoError(t, err)

		require.NotNil(t, embedPageHeader)
		require.Equal(t, "https://youtube.com", embedPageHeader.Get("Origin"))
		assertNoAuthHeaders(t, embedPageHeader)

		require.NotNil(t, watchHeader)
		require.Equal(t, VisionOSClient.UserAgent, watchHeader.Get("User-Agent"))
		require.Equal(t, "https://youtube.com", watchHeader.Get("Origin"))
		assertNoAuthHeaders(t, watchHeader)

		require.NotNil(t, embeddedHeader)
		require.Equal(t, "3", embeddedHeader.Get("X-Youtube-Client-Name"))
		require.Equal(t, "https://youtube.com", embeddedHeader.Get("Origin"))
		assertNoAuthHeaders(t, embeddedHeader)
	})

	t.Run("GetTranscript works for signed-in client", func(t *testing.T) {
		var timedtextHeader http.Header
		c := &Client{
			nowFunc: func() time.Time { return fixedTime },
			HTTPClient: &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					timedtextHeader = req.Header.Clone()
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(`<timedtext><body><p t="1000" d="500">hello world</p></body></timedtext>`)),
					}, nil
				}),
			},
		}
		require.NoError(t, c.SetCookiesFromFile(cookieFile))

		video := &Video{
			ID: "T9lV5-wbPqw",
			CaptionTracks: []CaptionTrack{
				{BaseURL: "https://www.youtube.com/api/timedtext?v=T9lV5-wbPqw", LanguageCode: "en"},
			},
		}
		tr, err := c.GetTranscript(video, "en")
		require.NoError(t, err)
		require.Len(t, tr, 1)
		require.Equal(t, "hello world", tr[0].Text)
		assertNoAuthHeaders(t, timedtextHeader)
	})
}

func TestSignedIn_NoSecretsInDebugLogs(t *testing.T) {
	var logBuf bytes.Buffer
	origDefault := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(origDefault) })

	secrets := []string{
		"SUPER_SECRET_LOGIN_INFO",
		"SUPER_SECRET_SAPISID",
		"SUPER_SECRET_1PAPISID",
		"SUPER_SECRET_3PAPISID",
		"SUPER_SECRET_USER_SESS",
		"SUPER_SECRET_DELEGATED_SESS",
		"SAPISIDHASH",
		"Authorization",
	}

	cookieFile := writeTestCookieFile(t,
		".youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\tSUPER_SECRET_LOGIN_INFO",
		".youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tSUPER_SECRET_SAPISID",
		".youtube.com\tTRUE\t/\tTRUE\t0\t__Secure-1PAPISID\tSUPER_SECRET_1PAPISID",
		".youtube.com\tTRUE\t/\tTRUE\t0\t__Secure-3PAPISID\tSUPER_SECRET_3PAPISID",
	)

	c := &Client{
		nowFunc: func() time.Time { return time.Unix(1700000000, 0) },
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/tv" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"tv-vis\"}},\"LOGGED_IN\":true,\"SESSION_INDEX\":\"0\",\"DATASYNC_ID\":\"SUPER_SECRET_DELEGATED_SESS||SUPER_SECRET_USER_SESS\"});")),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{}`)),
				}, nil
			}),
		},
	}
	require.NoError(t, c.SetCookiesFromFile(cookieFile))
	_, err := c.httpPostBodyBytes(context.Background(), "https://www.youtube.com/youtubei/v1/player", map[string]any{})
	require.NoError(t, err)

	logs := logBuf.String()
	require.NotEmpty(t, logs, "expected debug logs to be captured")
	for _, secret := range secrets {
		require.NotContains(t, logs, secret)
	}
}

func TestAnonymousRequest_Unchanged(t *testing.T) {
	var gotHeader http.Header
	var gotBody []byte
	c := &Client{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "" || req.URL.Path == "/" {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"anon-vis\"}},\"LOGGED_IN\":false});")),
					}, nil
				}
				gotHeader = req.Header.Clone()
				var err error
				gotBody, err = io.ReadAll(req.Body)
				require.NoError(t, err)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{}`)),
				}, nil
			}),
		},
	}

	c.assureClient()
	payload := map[string]string{"videoId": "T9lV5-wbPqw"}
	_, err := c.httpPostBodyBytes(context.Background(), "https://www.youtube.com/youtubei/v1/player?key="+c.client.Key, payload)
	require.NoError(t, err)

	require.Equal(t, `{"videoId":"T9lV5-wbPqw"}`, string(gotBody))
	require.Equal(t, "3", gotHeader.Get("X-Youtube-Client-Name"))
	require.Equal(t, VisionOSClient.Version, gotHeader.Get("X-Youtube-Client-Version"))
	require.Equal(t, VisionOSClient.UserAgent, gotHeader.Get("User-Agent"))
	require.Equal(t, "https://youtube.com", gotHeader.Get("Origin"))
	require.Equal(t, "navigate", gotHeader.Get("Sec-Fetch-Mode"))
	require.Equal(t, "application/json", gotHeader.Get("Content-Type"))
	require.Equal(t, "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8", gotHeader.Get("Accept"))
	require.Equal(t, "anon-vis", gotHeader.Get("X-Goog-Visitor-Id"))
	assertNoAuthHeaders(t, gotHeader)
}
