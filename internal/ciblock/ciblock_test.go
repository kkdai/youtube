package ciblock

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProber_ShouldSkip(t *testing.T) {
	err403 := errors.New("unexpected status code: 403")
	errUnplayable := errors.New("cannot playback and download, status: UNPLAYABLE, reason: Video unavailable")
	errBot := errors.New(errBotCheckMsg)
	err429 := errors.New("unexpected status code: 429")
	err404 := errors.New("unexpected status code: 404")
	err500 := errors.New("unexpected status code: 500")
	errPrivate := errors.New("user restricted access to this video")
	errLogin := errors.New("login required to confirm your age")

	tests := []struct {
		name           string
		isCI           bool
		err            error
		probeVideo     func(ctx context.Context, c clientSpec, vid string) error
		probePlaylist  func(ctx context.Context, id string) error
		wantSkip       bool
		wantAnnotation bool
	}{
		{
			name:           "all clients blocked with 403 and playlist succeeds -> skip",
			isCI:           true,
			err:            err403,
			probeVideo:     func(context.Context, clientSpec, string) error { return err403 },
			probePlaylist:  func(context.Context, string) error { return nil },
			wantSkip:       true,
			wantAnnotation: true,
		},
		{
			name:           "all clients blocked with UNPLAYABLE and playlist succeeds -> skip",
			isCI:           true,
			err:            errUnplayable,
			probeVideo:     func(context.Context, clientSpec, string) error { return errUnplayable },
			probePlaylist:  func(context.Context, string) error { return nil },
			wantSkip:       true,
			wantAnnotation: true,
		},
		{
			name: "one client succeeds -> do not skip",
			isCI: true,
			err:  err403,
			probeVideo: func(_ context.Context, c clientSpec, _ string) error {
				if c.name == "ANDROID" {
					return nil
				}
				return err403
			},
			probePlaylist: func(context.Context, string) error { return nil },
			wantSkip:      false,
		},
		{
			name: "one probe gets 500 -> do not skip",
			isCI: true,
			err:  err403,
			probeVideo: func(_ context.Context, c clientSpec, _ string) error {
				if c.name == "WEB" {
					return err500
				}
				return err403
			},
			probePlaylist: func(context.Context, string) error { return nil },
			wantSkip:      false,
		},
		{
			name: "one probe gets 404 -> do not skip",
			isCI: true,
			err:  err403,
			probeVideo: func(_ context.Context, c clientSpec, _ string) error {
				if c.name == "WEB_EMBEDDED_PLAYER" {
					return err404
				}
				return err403
			},
			probePlaylist: func(context.Context, string) error { return nil },
			wantSkip:      false,
		},
		{
			name:          "playlist fails -> do not skip",
			isCI:          true,
			err:           err403,
			probeVideo:    func(context.Context, clientSpec, string) error { return err403 },
			probePlaylist: func(context.Context, string) error { return err500 },
			wantSkip:      false,
		},
		{
			name:          "not GitHub Actions -> do not skip on 403",
			isCI:          false,
			err:           err403,
			probeVideo:    func(context.Context, clientSpec, string) error { return err403 },
			probePlaylist: func(context.Context, string) error { return nil },
			wantSkip:      false,
		},
		{
			name:          "404 error never skips",
			isCI:          true,
			err:           err404,
			probeVideo:    func(context.Context, clientSpec, string) error { return err403 },
			probePlaylist: func(context.Context, string) error { return nil },
			wantSkip:      false,
		},
		{
			name:          "500 error never skips",
			isCI:          true,
			err:           err500,
			probeVideo:    func(context.Context, clientSpec, string) error { return err403 },
			probePlaylist: func(context.Context, string) error { return nil },
			wantSkip:      false,
		},
		{
			name:          "private video never skips",
			isCI:          true,
			err:           errPrivate,
			probeVideo:    func(context.Context, clientSpec, string) error { return err403 },
			probePlaylist: func(context.Context, string) error { return nil },
			wantSkip:      false,
		},
		{
			name:          "login required never skips",
			isCI:          true,
			err:           errLogin,
			probeVideo:    func(context.Context, clientSpec, string) error { return err403 },
			probePlaylist: func(context.Context, string) error { return nil },
			wantSkip:      false,
		},
		{
			name:     "known bot check skips locally without annotation",
			isCI:     false,
			err:      errBot,
			wantSkip: true,
		},
		{
			name:           "known bot check in CI skips with annotation",
			isCI:           true,
			err:            errBot,
			wantSkip:       true,
			wantAnnotation: true,
		},
		{
			name:     "known 429 skips locally without annotation",
			isCI:     false,
			err:      err429,
			wantSkip: true,
		},
		{
			name:           "known 429 in CI skips with annotation",
			isCI:           true,
			err:            err429,
			wantSkip:       true,
			wantAnnotation: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			p := newProber()
			p.stdout = &out
			p.isCI = func() bool { return tc.isCI }
			p.probeVideo = tc.probeVideo
			p.probePlaylist = tc.probePlaylist

			skip, _ := p.shouldSkip(tc.err)
			require.Equal(t, tc.wantSkip, skip)
			if tc.wantAnnotation {
				require.True(t, strings.HasPrefix(out.String(), "::warning title="), "got %q", out.String())
			} else {
				require.Empty(t, out.String())
			}
		})
	}
}

func TestProber_ProbeLimitAndNoNegativeCache(t *testing.T) {
	err403 := errors.New("unexpected status code: 403")
	var videoProbeCalls atomic.Int32
	var blockNow atomic.Bool

	var out bytes.Buffer
	p := newProber()
	p.stdout = &out
	p.isCI = func() bool { return true }
	p.maxProbes = 3
	p.clients = []clientSpec{visionOSProbeClient}
	p.videos = []string{"rFejpH_tAHM"}
	p.probePlaylist = func(context.Context, string) error { return nil }
	p.probeVideo = func(context.Context, clientSpec, string) error {
		videoProbeCalls.Add(1)
		if blockNow.Load() {
			return err403
		}
		return nil
	}

	// First two probes: not blocked (must NOT permanently cache negative result).
	skip, _ := p.shouldSkip(err403)
	require.False(t, skip)
	skip, _ = p.shouldSkip(err403)
	require.False(t, skip)
	require.Equal(t, int32(2), videoProbeCalls.Load())

	// Third probe: now blocked -> skips and caches positive result.
	blockNow.Store(true)
	skip, _ = p.shouldSkip(err403)
	require.True(t, skip)
	require.Equal(t, int32(3), videoProbeCalls.Load())

	// Subsequent call uses cache without probing again and prints annotation only once.
	skip, _ = p.shouldSkip(err403)
	require.True(t, skip)
	require.Equal(t, int32(3), videoProbeCalls.Load())
	require.Equal(t, 1, strings.Count(out.String(), "::warning title="))
}

func TestProber_MaxProbesStopsProbing(t *testing.T) {
	err403 := errors.New("unexpected status code: 403")
	var calls atomic.Int32

	p := newProber()
	p.isCI = func() bool { return true }
	p.maxProbes = 3
	p.clients = []clientSpec{visionOSProbeClient}
	p.videos = []string{"rFejpH_tAHM"}
	p.probePlaylist = func(context.Context, string) error { return nil }
	p.probeVideo = func(context.Context, clientSpec, string) error {
		calls.Add(1)
		return nil
	}

	for range 5 {
		skip, _ := p.shouldSkip(err403)
		require.False(t, skip)
	}
	require.Equal(t, int32(3), calls.Load())
}

func TestProber_ConcurrentAnnotationOnce(t *testing.T) {
	err403 := errors.New("unexpected status code: 403")

	var outMu sync.Mutex
	var out bytes.Buffer
	safeOut := writerFunc(func(b []byte) (int, error) {
		outMu.Lock()
		defer outMu.Unlock()
		return out.Write(b)
	})

	p := newProber()
	p.stdout = safeOut
	p.isCI = func() bool { return true }
	p.maxProbes = 10
	p.clients = []clientSpec{visionOSProbeClient}
	p.videos = []string{"rFejpH_tAHM"}
	p.probePlaylist = func(context.Context, string) error { return nil }
	p.probeVideo = func(context.Context, clientSpec, string) error { return err403 }

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			skip, _ := p.shouldSkip(err403)
			require.True(t, skip)
		}()
	}
	wg.Wait()

	require.Equal(t, 1, strings.Count(out.String(), "::warning title="))
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestProber_SimulatedHTTPBlock(t *testing.T) {
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Path == "" || req.URL.Path == "/":
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"v1\"}}});")),
			}, nil
		case strings.HasPrefix(req.URL.Path, "/youtubei/v1/browse"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"contents":{"playlistVideoRenderer":{"videoId":"abc"}}}`)),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusForbidden,
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		}
	})

	err403 := errors.New("unexpected status code: 403")

	t.Run("CI skips with single annotation", func(t *testing.T) {
		var out bytes.Buffer
		p := newProber()
		p.stdout = &out
		p.transport = transport
		p.isCI = func() bool { return true }

		skip, _ := p.shouldSkip(err403)
		require.True(t, skip)
		require.Equal(t, 1, strings.Count(out.String(), "::warning title="))

		// Second call hits cache, still 1 annotation.
		skip, _ = p.shouldSkip(err403)
		require.True(t, skip)
		require.Equal(t, 1, strings.Count(out.String(), "::warning title="))
	})

	t.Run("non-CI does not skip", func(t *testing.T) {
		var out bytes.Buffer
		p := newProber()
		p.stdout = &out
		p.transport = transport
		p.isCI = func() bool { return false }

		skip, _ := p.shouldSkip(err403)
		require.False(t, skip)
		require.Empty(t, out.String())
	})
}

func TestProber_KnownBlockAnnotationSanitizedAndSharedAcrossPaths(t *testing.T) {
	errSorry := errors.New("youtube rate limited the requests: Get \"https://www.google.com/sorry/index?continue=https://www.youtube.com/&q=100%25\nip=1.2.3.4\"")
	err403 := errors.New("unexpected status code: 403")

	t.Run("known block annotation omits raw URL and probe claim", func(t *testing.T) {
		var out bytes.Buffer
		p := newProber()
		p.stdout = &out
		p.isCI = func() bool { return true }
		p.probeVideo = func(context.Context, clientSpec, string) error { return err403 }
		p.probePlaylist = func(context.Context, string) error { return nil }

		skip, _ := p.shouldSkip(errSorry)
		require.True(t, skip)

		ann := out.String()
		require.Equal(t, 1, strings.Count(ann, "::warning title="))
		require.Equal(t, 1, strings.Count(ann, "\n"))
		require.NotContains(t, ann, "google.com/sorry")
		require.NotContains(t, ann, "1.2.3.4")
		require.NotContains(t, ann, "all probe clients failed")

		// Subsequent probed block in the same process does not emit a second warning.
		skip, _ = p.shouldSkip(err403)
		require.True(t, skip)
		require.Equal(t, 1, strings.Count(out.String(), "::warning title="))
	})

	t.Run("probed block then known block still emits only one annotation", func(t *testing.T) {
		var out bytes.Buffer
		p := newProber()
		p.stdout = &out
		p.isCI = func() bool { return true }
		p.probeVideo = func(context.Context, clientSpec, string) error { return err403 }
		p.probePlaylist = func(context.Context, string) error { return nil }

		skip, _ := p.shouldSkip(err403)
		require.True(t, skip)
		require.Contains(t, out.String(), "all probe clients failed")

		skip, _ = p.shouldSkip(errSorry)
		require.True(t, skip)
		require.Equal(t, 1, strings.Count(out.String(), "::warning title="))
	})

	t.Run("shouldSkipKnown ignores 403 for playlist control tests", func(t *testing.T) {
		var out bytes.Buffer
		p := newProber()
		p.stdout = &out
		p.isCI = func() bool { return true }

		skip, _ := p.shouldSkipKnown(err403)
		require.False(t, skip)
		require.Empty(t, out.String())

		skip, _ = p.shouldSkipKnown(errSorry)
		require.True(t, skip)
		require.Equal(t, 1, strings.Count(out.String(), "::warning title="))
	})

	t.Run("escapeAnnotation escapes percent and newlines", func(t *testing.T) {
		require.Equal(t, "100%25%0Aline2%0Dline3", escapeAnnotation("100%\nline2\rline3"))
	})
}
