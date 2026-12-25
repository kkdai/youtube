package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func makePayload(size int) []byte {
	b := make([]byte, size)
	for i := range b {
		b[i] = byte((i*31 + 17) & 0xff)
	}
	return b
}

func makePlayerJSON(format Format) []byte {
	resp := playerResponseData{}
	resp.PlayabilityStatus.Status = "OK"
	resp.VideoDetails.VideoID = "testVideoID"
	resp.StreamingData.AdaptiveFormats = []Format{format}
	b, _ := json.Marshal(resp)
	return b
}

func makeWatchHTML() []byte {
	return []byte(`<html><script>var ytInitialPlayerResponse = {"playabilityStatus":{"status":"OK"},"streamingData":{"formats":[{"itag":18,"url":"https://example.com"}]},"microformat":{"playerMicroformatRenderer":{"publishDate":"2025-01-01"}}};</script></html>`)
}

func makeRangeResponse(payload []byte, rangeHeader string) *http.Response {
	var start, end int
	_, _ = fmt.Sscanf(rangeHeader, "bytes=%d-%d", &start, &end)
	slice := payload[start : end+1]
	return &http.Response{
		StatusCode: http.StatusPartialContent,
		Status:     "206 Partial Content",
		Header:     http.Header{"Content-Range": {fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload))}},
		Body:       io.NopCloser(bytes.NewReader(slice)),
	}
}

func makeStatusResponse(code int) *http.Response {
	return &http.Response{
		StatusCode: code,
		Status:     fmt.Sprintf("%d %s", code, http.StatusText(code)),
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader("")),
	}
}

func newStubClient(fn roundTripFunc, chunkSize int64, maxRoutines int) *Client {
	return &Client{
		HTTPClient:   &http.Client{Transport: fn},
		ChunkSize:    chunkSize,
		MaxRoutines:  maxRoutines,
		client:       &ClientInfo{Name: "ANDROID", Version: "1", AndroidVersion: 11, UserAgent: "test-ua"},
		retryBackoff: func(int) time.Duration { return 0 },
	}
}

func TestGetStream_RefreshesURLOn403AndPreservesContent(t *testing.T) {
	const chunkSize = 1024
	payload := makePayload(4 * chunkSize)

	var (
		refreshCalls atomic.Int32
		mu           sync.Mutex
		chunkHits    = map[string]int{}
		seenVisitor  string
	)

	origFormat := Format{
		ItagNo:        137,
		URL:           "https://media.example/v0",
		ContentLength: int64(len(payload)),
		LastModified:  "1700000000000000",
	}
	origVideo := Video{ID: "testVideoID", Formats: FormatList{origFormat}}

	client := newStubClient(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Host == "www.youtube.com" && (req.URL.Path == "" || req.URL.Path == "/"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"v1\"}}})")),
			}, nil
		case strings.HasPrefix(req.URL.Path, "/youtubei/v1/player"):
			n := refreshCalls.Add(1)
			mu.Lock()
			seenVisitor = req.Header.Get("x-goog-visitor-id")
			mu.Unlock()
			f := origFormat
			f.URL = fmt.Sprintf("https://media.example/v%d", n)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader(makePlayerJSON(f))),
			}, nil
		case req.URL.Path == "/watch":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader(makeWatchHTML())),
			}, nil
		case req.URL.Host == "media.example":
			rng := req.Header.Get("Range")
			mu.Lock()
			chunkHits[rng]++
			mu.Unlock()
			// Reject chunk 2 on initial URL (v0), succeed on refreshed URL (v1).
			if req.URL.Path == "/v0" && rng == "bytes=2048-3071" {
				return makeStatusResponse(http.StatusForbidden), nil
			}
			return makeRangeResponse(payload, rng), nil
		default:
			t.Fatalf("unexpected request: %s", req.URL)
			return nil, nil
		}
	}, chunkSize, 1)

	client.visitorId.value = "stale-visitor"
	client.visitorId.updated = time.Now()

	videoCopy := origVideo
	formatCopy := origFormat
	r, n, err := client.GetStreamContext(context.Background(), &videoCopy, &formatCopy)
	require.NoError(t, err)
	require.Equal(t, int64(len(payload)), n)

	got, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	require.Equal(t, payload, got)
	require.Equal(t, int32(1), refreshCalls.Load())
	require.Equal(t, "v1", seenVisitor)
	// Chunks 0 and 1 completed before 403 and were not re-downloaded.
	require.Equal(t, 1, chunkHits["bytes=0-1023"])
	require.Equal(t, 1, chunkHits["bytes=1024-2047"])
	require.Equal(t, 2, chunkHits["bytes=2048-3071"])
	require.Equal(t, 1, chunkHits["bytes=3072-4095"])
	// Caller's Video and Format were not mutated.
	require.Equal(t, origFormat.URL, formatCopy.URL)
	require.Equal(t, origVideo.ID, videoCopy.ID)
}

func TestGetStream_FormatMismatchReturns403(t *testing.T) {
	const chunkSize = 1024
	payload := makePayload(2 * chunkSize)

	baseFormat := Format{
		ItagNo:        140,
		URL:           "https://media.example/v0",
		ContentLength: int64(len(payload)),
		LastModified:  "1700000000000000",
		AudioTrack: &struct {
			DisplayName    string `json:"displayName"`
			ID             string `json:"id"`
			AudioIsDefault bool   `json:"audioIsDefault"`
		}{DisplayName: "English", ID: "en.4", AudioIsDefault: true},
	}

	tests := []struct {
		name   string
		mutate func(*Format)
	}{
		{
			name:   "different ContentLength",
			mutate: func(f *Format) { f.ContentLength += 128 },
		},
		{
			name:   "different LastModified",
			mutate: func(f *Format) { f.LastModified = "1700000000000999" },
		},
		{
			name: "different AudioTrack ID",
			mutate: func(f *Format) {
				f.AudioTrack = &struct {
					DisplayName    string `json:"displayName"`
					ID             string `json:"id"`
					AudioIsDefault bool   `json:"audioIsDefault"`
				}{DisplayName: "Spanish", ID: "es.4", AudioIsDefault: false}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			client := newStubClient(func(req *http.Request) (*http.Response, error) {
				switch {
				case req.URL.Host == "www.youtube.com" && (req.URL.Path == "" || req.URL.Path == "/"):
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"v1\"}}})")),
					}, nil
				case strings.HasPrefix(req.URL.Path, "/youtubei/v1/player"):
					f := baseFormat
					f.URL = "https://media.example/v1"
					tc.mutate(&f)
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(bytes.NewReader(makePlayerJSON(f))),
					}, nil
				case req.URL.Path == "/watch":
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(bytes.NewReader(makeWatchHTML())),
					}, nil
				case req.URL.Host == "media.example":
					return makeStatusResponse(http.StatusForbidden), nil
				default:
					return makeStatusResponse(http.StatusNotFound), nil
				}
			}, chunkSize, 1)

			v := &Video{ID: "testVideoID", Formats: FormatList{baseFormat}}
			f := baseFormat
			r, _, err := client.GetStreamContext(context.Background(), v, &f)
			require.NoError(t, err)
			_, err = io.ReadAll(r)
			_ = r.Close()

			var statusErr ErrUnexpectedStatusCode
			require.ErrorAs(t, err, &statusErr)
			require.Equal(t, ErrUnexpectedStatusCode(http.StatusForbidden), statusErr)
		})
	}
}

func TestGetStream_Persistent403StopsAfterMaxRefreshes(t *testing.T) {
	const chunkSize = 1024
	payload := makePayload(2 * chunkSize)
	var refreshCalls atomic.Int32

	origFormat := Format{
		ItagNo:        137,
		URL:           "https://media.example/v0",
		ContentLength: int64(len(payload)),
		LastModified:  "1700000000000000",
	}

	client := newStubClient(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Host == "www.youtube.com" && (req.URL.Path == "" || req.URL.Path == "/"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"v1\"}}})")),
			}, nil
		case strings.HasPrefix(req.URL.Path, "/youtubei/v1/player"):
			n := refreshCalls.Add(1)
			f := origFormat
			f.URL = fmt.Sprintf("https://media.example/v%d", n)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader(makePlayerJSON(f))),
			}, nil
		case req.URL.Path == "/watch":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader(makeWatchHTML())),
			}, nil
		case req.URL.Host == "media.example":
			return makeStatusResponse(http.StatusForbidden), nil
		default:
			return makeStatusResponse(http.StatusNotFound), nil
		}
	}, chunkSize, 1)

	v := &Video{ID: "testVideoID", Formats: FormatList{origFormat}}
	f := origFormat
	r, _, err := client.GetStreamContext(context.Background(), v, &f)
	require.NoError(t, err)
	_, err = io.ReadAll(r)
	_ = r.Close()

	var statusErr ErrUnexpectedStatusCode
	require.ErrorAs(t, err, &statusErr)
	require.Equal(t, ErrUnexpectedStatusCode(http.StatusForbidden), statusErr)
	require.Equal(t, int32(maxURLRefreshes), refreshCalls.Load())
}

func TestGetStream_Concurrent403RefreshesOnce(t *testing.T) {
	const (
		chunkSize = 1024
		routines  = 4
	)
	payload := makePayload(routines * chunkSize)

	var (
		refreshCalls atomic.Int32
		v0Hits       atomic.Int32
		allHitV0     = make(chan struct{})
	)

	origFormat := Format{
		ItagNo:        137,
		URL:           "https://media.example/v0",
		ContentLength: int64(len(payload)),
		LastModified:  "1700000000000000",
	}

	client := newStubClient(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Host == "www.youtube.com" && (req.URL.Path == "" || req.URL.Path == "/"):
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"v1\"}}})")),
			}, nil
		case strings.HasPrefix(req.URL.Path, "/youtubei/v1/player"):
			n := refreshCalls.Add(1)
			f := origFormat
			f.URL = fmt.Sprintf("https://media.example/v%d", n)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader(makePlayerJSON(f))),
			}, nil
		case req.URL.Path == "/watch":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader(makeWatchHTML())),
			}, nil
		case req.URL.Host == "media.example":
			if req.URL.Path == "/v0" {
				// Synchronize all 4 goroutines so they all receive 403 at generation 0 simultaneously.
				if v0Hits.Add(1) == routines {
					close(allHitV0)
				}
				<-allHitV0
				return makeStatusResponse(http.StatusForbidden), nil
			}
			return makeRangeResponse(payload, req.Header.Get("Range")), nil
		default:
			return makeStatusResponse(http.StatusNotFound), nil
		}
	}, chunkSize, routines)

	v := &Video{ID: "testVideoID", Formats: FormatList{origFormat}}
	f := origFormat
	r, _, err := client.GetStreamContext(context.Background(), v, &f)
	require.NoError(t, err)

	got, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	require.Equal(t, payload, got)
	require.Equal(t, int32(1), refreshCalls.Load())
}

func TestGetStream_ContextCancelStopsImmediately(t *testing.T) {
	const chunkSize = 1024
	payload := makePayload(2 * chunkSize)
	var refreshCalls atomic.Int32
	first403 := make(chan struct{}, 1)

	origFormat := Format{
		ItagNo:        137,
		URL:           "https://media.example/v0",
		ContentLength: int64(len(payload)),
		LastModified:  "1700000000000000",
	}

	client := newStubClient(func(req *http.Request) (*http.Response, error) {
		if strings.HasPrefix(req.URL.Path, "/youtubei/v1/player") {
			refreshCalls.Add(1)
		}
		if req.URL.Host == "media.example" {
			select {
			case first403 <- struct{}{}:
			default:
			}
			return makeStatusResponse(http.StatusForbidden), nil
		}
		return makeStatusResponse(http.StatusOK), nil
	}, chunkSize, 1)
	client.retryBackoff = func(int) time.Duration { return 5 * time.Second }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	v := &Video{ID: "testVideoID", Formats: FormatList{origFormat}}
	f := origFormat
	r, _, err := client.GetStreamContext(ctx, v, &f)
	require.NoError(t, err)

	go func() {
		<-first403
		cancel()
	}()

	start := time.Now()
	_, err = io.ReadAll(r)
	_ = r.Close()
	elapsed := time.Since(start)

	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, elapsed, time.Second)
	require.Equal(t, int32(0), refreshCalls.Load())
}

func TestGetStream_Retries5xxOnSameURL(t *testing.T) {
	const chunkSize = 1024
	payload := makePayload(2 * chunkSize)
	var (
		refreshCalls atomic.Int32
		chunk0Calls  atomic.Int32
	)

	origFormat := Format{
		ItagNo:        137,
		URL:           "https://media.example/v0",
		ContentLength: int64(len(payload)),
		LastModified:  "1700000000000000",
	}

	client := newStubClient(func(req *http.Request) (*http.Response, error) {
		if strings.HasPrefix(req.URL.Path, "/youtubei/v1/player") {
			refreshCalls.Add(1)
		}
		if req.URL.Host == "media.example" {
			rng := req.Header.Get("Range")
			if rng == "bytes=0-1023" && chunk0Calls.Add(1) <= 2 {
				return makeStatusResponse(http.StatusServiceUnavailable), nil
			}
			return makeRangeResponse(payload, rng), nil
		}
		return makeStatusResponse(http.StatusNotFound), nil
	}, chunkSize, 1)

	v := &Video{ID: "testVideoID", Formats: FormatList{origFormat}}
	f := origFormat
	r, _, err := client.GetStreamContext(context.Background(), v, &f)
	require.NoError(t, err)

	got, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	require.Equal(t, payload, got)
	require.Equal(t, int32(0), refreshCalls.Load())
	require.Equal(t, int32(3), chunk0Calls.Load())
}

func TestGetStream_ConcurrentGetVideoNoRaceAndPreservesVisitorID(t *testing.T) {
	const chunkSize = 1024
	payload := makePayload(2 * chunkSize)

	refreshStarted := make(chan struct{})
	releaseRefresh := make(chan struct{})
	var refreshOnce sync.Once

	origFormat := Format{
		ItagNo:        137,
		URL:           "https://media.example/v0",
		ContentLength: int64(len(payload)),
		LastModified:  "1700000000000000",
	}

	client := newStubClient(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Host == "www.youtube.com" && (req.URL.Path == "" || req.URL.Path == "/"):
			refreshOnce.Do(func() {
				close(refreshStarted)
				<-releaseRefresh
			})
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"refreshed-visitor\"}}})")),
			}, nil
		case strings.HasPrefix(req.URL.Path, "/youtubei/v1/player"):
			f := origFormat
			f.URL = "https://media.example/v1"
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader(makePlayerJSON(f))),
			}, nil
		case req.URL.Path == "/watch":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(bytes.NewReader(makeWatchHTML())),
			}, nil
		case req.URL.Host == "media.example":
			if req.URL.Path == "/v0" {
				return makeStatusResponse(http.StatusForbidden), nil
			}
			return makeRangeResponse(payload, req.Header.Get("Range")), nil
		default:
			return makeStatusResponse(http.StatusNotFound), nil
		}
	}, chunkSize, 2)

	client.visitorId.value = "orig-visitor"
	client.visitorId.updated = time.Now()

	v := &Video{ID: "testVideoID", Formats: FormatList{origFormat}}
	f := origFormat
	r, _, err := client.GetStreamContext(context.Background(), v, &f)
	require.NoError(t, err)

	readDone := make(chan error, 1)
	var got []byte
	go func() {
		var rerr error
		got, rerr = io.ReadAll(r)
		_ = r.Close()
		readDone <- rerr
	}()

	// Wait until the background refresh is actively in progress, then call GetVideo on the same Client.
	<-refreshStarted
	v2, err := client.GetVideo("testVideoID")
	require.NoError(t, err)
	require.NotEmpty(t, v2.Formats)
	close(releaseRefresh)

	require.NoError(t, <-readDone)
	require.Equal(t, payload, got)
	require.Equal(t, "orig-visitor", client.visitorId.value)
}
