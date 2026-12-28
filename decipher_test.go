package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// syntheticEJSPlayer is a minimal hand-written JS IIFE accepted by yt-dlp/ejs.
// It reverses n and reverses+drops-first-char on s.
const syntheticEJSPlayer = `(function(){
  var _cfg = {signatureTimestamp:20789001};
  function FakeURL(u){this.p={};}
  FakeURL.prototype.set=function(k,v){this.p[k]=v;};
  FakeURL.prototype.get=function(k){return this.p[k];};
  FakeURL.prototype.clone=function(){return this;};
  FakeURL.prototype.decipher=function(){
    if(this.p.n){this.p.n=this.p.n.split("").reverse().join("");}
    if(this.p.s){this.p.s=this.p.s.split("").reverse().join("").slice(1);}
  };
  function buildURL(raw, sp, sig){
    var u=new FakeURL(raw);
    u.set("alr","yes");
    if(sig!==undefined){u.set(sp,sig);}
    return u;
  }
}).call(this);`

// syntheticEJSPlayerV2 transforms n and s differently so tests can prove which
// player was used to solve a format.
const syntheticEJSPlayerV2 = `(function(){
  var _cfg = {sts:20790};
  function FakeURL(u){this.p={};}
  FakeURL.prototype.set=function(k,v){this.p[k]=v;};
  FakeURL.prototype.get=function(k){return this.p[k];};
  FakeURL.prototype.clone=function(){return this;};
  FakeURL.prototype.decipher=function(){
    if(this.p.n){this.p.n="v2_"+this.p.n;}
    if(this.p.s){this.p.s="v2_"+this.p.s;}
  };
  function buildURL(raw, sp, sig){
    var u=new FakeURL(raw);
    u.set("alr","yes");
    if(sig!==undefined){u.set(sp,sig);}
    return u;
  }
}).call(this);`

type decipherTestTransport func(*http.Request) (*http.Response, error)

func (f decipherTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestGetStreamURLDecipherAndUnThrottle(t *testing.T) {
	for _, cipher := range []bool{false, true} {
		name := "direct"
		if cipher {
			name = "signatureCipher"
		}
		t.Run(name, func(t *testing.T) {
			for _, rawQuery := range []string{
				"n=abc123&v=video-id&itag=140&tag=one&tag=two&token=a%2Bb%26c",
				"n=abc123&itag=140",
				"v=video-id&itag=140",
				"n=&v=video-id&itag=140",
			} {
				t.Run(rawQuery, func(t *testing.T) {
					want, err := url.ParseQuery(rawQuery)
					require.NoError(t, err)
					if want.Get("n") != "" {
						want.Set("n", "321cba")
					}
					var requests atomic.Int32
					client := Client{
						client: &WebClient,
						HTTPClient: &http.Client{Transport: decipherTestTransport(func(req *http.Request) (*http.Response, error) {
							requests.Add(1)
							var body string
							switch req.URL.Path {
							case "/embed/test-video":
								body = `<script src="/s/player/test/player_ias.vflset/en_US/base.js"></script>`
							case "/s/player/test/player_ias.vflset/en_US/base.js":
								body = syntheticEJSPlayer
							default:
								t.Fatalf("unexpected request: %s", req.URL)
							}
							return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
						})},
					}
					format := Format{URL: "https://media.example/videoplayback?" + rawQuery}
					if cipher {
						format.Cipher = url.Values{
							"url": {format.URL}, "s": {"abcdef"}, "sp": {"sig"},
						}.Encode()
						format.URL = ""
						want.Set("sig", "edcba")
					}

					got, err := client.GetStreamURLContext(context.Background(), &Video{ID: "test-video"}, &format)
					require.NoError(t, err)

					if !cipher && want.Get("n") == "" {
						require.Equal(t, int32(0), requests.Load(), "direct URL without n must make zero HTTP requests")
						require.Equal(t, format.URL, got, "direct URL without n must be returned unchanged without re-encoding")
						return
					}

					parsed, err := url.Parse(got)
					require.NoError(t, err)
					require.Equal(t, "https", parsed.Scheme)
					require.Equal(t, "media.example", parsed.Host)
					require.Equal(t, "/videoplayback", parsed.Path)
					require.Equal(t, want, parsed.Query())
				})
			}
		})
	}
}

func TestUnThrottleNoNParamMakesZeroRequestsAndDoesNotReencode(t *testing.T) {
	// Intentionally non-alphabetical query params and %20 encoding that url.Values.Encode would rewrite.
	origURL := "https://media.example/videoplayback?z=1&a=hello%20world&itag=140"
	client := Client{
		client: &VisionOSClient,
		HTTPClient: &http.Client{Transport: decipherTestTransport(func(req *http.Request) (*http.Response, error) {
			t.Fatalf("unexpected HTTP request for URL without n parameter: %s", req.URL)
			return nil, nil
		})},
	}

	got, err := client.GetStreamURLContext(context.Background(), &Video{ID: "test-video"}, &Format{URL: origURL})
	require.NoError(t, err)
	require.Equal(t, origURL, got)
}

func TestTVClientSignatureTimestampAndOtherClientsUnchanged(t *testing.T) {
	t.Run("TVClient sends integer signatureTimestamp and TV device fields", func(t *testing.T) {
		var gotBody map[string]any
		client := Client{
			client: &TVClient,
			HTTPClient: &http.Client{Transport: decipherTestTransport(func(req *http.Request) (*http.Response, error) {
				var body string
				switch req.URL.Path {
				case "/embed/testVideoID1":
					body = `<script src="/s/player/p1/player_ias.vflset/en_US/base.js"></script>`
				case "/s/player/p1/player_ias.vflset/en_US/base.js":
					body = syntheticEJSPlayer
				case "/tv":
					body = "\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"tv-visitor\"}}});"
				case "/youtubei/v1/player":
					require.NoError(t, json.NewDecoder(req.Body).Decode(&gotBody))
					body = string(makePlayerJSON(Format{ItagNo: 140, URL: "https://media.example/v?itag=140"}))
				case "/watch":
					require.Equal(t, VisionOSClient.UserAgent, req.UserAgent())
					body = string(makeWatchHTML())
				default:
					t.Fatalf("unexpected request: %s", req.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
			})},
		}

		v, err := client.GetVideoContext(context.Background(), "testVideoID1")
		require.NoError(t, err)
		require.Equal(t, "/s/player/p1/player_ias.vflset/en_US/base.js", v.playerPath)

		cpc := gotBody["playbackContext"].(map[string]any)["contentPlaybackContext"].(map[string]any)
		// JSON decodes numbers as float64; 20789001 verifies all 8 digits are captured as an integer.
		require.Equal(t, float64(20789001), cpc["signatureTimestamp"])

		ci := gotBody["context"].(map[string]any)["client"].(map[string]any)
		require.Equal(t, "TVHTML5", ci["clientName"])
		require.Equal(t, "5.20260707", ci["clientVersion"])
		require.Equal(t, "Samsung", ci["deviceMake"])
		require.Equal(t, "UKS9800", ci["deviceModel"])
		require.Equal(t, "Tizen", ci["osName"])
		require.Equal(t, "2.4.0", ci["osVersion"])
	})

	t.Run("non-TV client omits signatureTimestamp and TV device fields", func(t *testing.T) {
		var gotBody map[string]any
		client := Client{
			client: &VisionOSClient,
			HTTPClient: &http.Client{Transport: decipherTestTransport(func(req *http.Request) (*http.Response, error) {
				var body string
				switch req.URL.Path {
				case "", "/":
					body = "\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"vis\"}}});"
				case "/youtubei/v1/player":
					require.NoError(t, json.NewDecoder(req.Body).Decode(&gotBody))
					body = `{}`
				default:
					t.Fatalf("unexpected request: %s", req.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
			})},
		}

		_, err := client.videoDataByInnertube(context.Background(), "testVideoID1")
		require.NoError(t, err)

		cpc := gotBody["playbackContext"].(map[string]any)["contentPlaybackContext"].(map[string]any)
		require.NotContains(t, cpc, "signatureTimestamp")

		ci := gotBody["context"].(map[string]any)["client"].(map[string]any)
		require.NotContains(t, ci, "deviceMake")
		require.NotContains(t, ci, "osName")
		require.NotContains(t, ci, "osVersion")
	})
}

func TestTVClientUsesSamePlayerForSignatureAndTimestamp(t *testing.T) {
	var embedCalls atomic.Int32
	cipher := url.Values{
		"url": {"https://media.example/videoplayback?n=abc123&itag=140"},
		"s":   {"abcdef"},
		"sp":  {"sig"},
	}.Encode()

	client := Client{
		client: &TVClient,
		HTTPClient: &http.Client{Transport: decipherTestTransport(func(req *http.Request) (*http.Response, error) {
			var body string
			switch req.URL.Path {
			case "/embed/testVideoID1":
				// First embed serves player p1; any subsequent embed serves player p2.
				if embedCalls.Add(1) == 1 {
					body = `<script src="/s/player/p1/player_ias.vflset/en_US/base.js"></script>`
				} else {
					body = `<script src="/s/player/p2/player_ias.vflset/en_US/base.js"></script>`
				}
			case "/s/player/p1/player_ias.vflset/en_US/base.js":
				body = syntheticEJSPlayer
			case "/s/player/p2/player_ias.vflset/en_US/base.js":
				body = syntheticEJSPlayerV2
			case "/tv":
				body = "\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"tv-visitor\"}}});"
			case "/youtubei/v1/player":
				body = string(makePlayerJSON(Format{ItagNo: 140, Cipher: cipher}))
			case "/watch":
				body = string(makeWatchHTML())
			default:
				t.Fatalf("unexpected request: %s", req.URL)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})},
	}

	video, err := client.GetVideoContext(context.Background(), "testVideoID1")
	require.NoError(t, err)
	require.Equal(t, int32(1), embedCalls.Load())

	// Even though a second embed call would return p2, GetStreamURL must use p1
	// (reversing n and reversing+slicing sig, not prefixing "v2_").
	gotURL, err := client.GetStreamURLContext(context.Background(), video, &video.Formats[0])
	require.NoError(t, err)
	require.Equal(t, int32(1), embedCalls.Load(), "GetStreamURL must not re-fetch embed when video.playerPath is set")

	parsed, err := url.Parse(gotURL)
	require.NoError(t, err)
	require.Equal(t, "321cba", parsed.Query().Get("n"))
	require.Equal(t, "edcba", parsed.Query().Get("sig"))

	// A user-constructed Video without playerPath falls back to looking up embed (getting p2).
	userVideo := &Video{ID: "testVideoID1"}
	gotFallback, err := client.GetStreamURLContext(context.Background(), userVideo, &video.Formats[0])
	require.NoError(t, err)
	require.Equal(t, int32(2), embedCalls.Load())

	parsedFallback, err := url.Parse(gotFallback)
	require.NoError(t, err)
	require.Equal(t, "v2_abc123", parsedFallback.Query().Get("n"))
	require.Equal(t, "v2_abcdef", parsedFallback.Query().Get("sig"))
}

func TestTVClient403RefreshUsesRefreshedPlayer(t *testing.T) {
	const chunkSize = 1024
	payload := makePayload(2 * chunkSize)

	var embedCalls atomic.Int32
	var mediaCalls atomic.Int32

	makeCipher := func(tag string) string {
		return url.Values{
			"url": {fmt.Sprintf("https://media.example/%s?n=abc123&itag=140", tag)},
			"s":   {"abcdef"},
			"sp":  {"sig"},
		}.Encode()
	}

	client := Client{
		client:       &TVClient,
		ChunkSize:    chunkSize,
		MaxRoutines:  1,
		retryBackoff: func(int) time.Duration { return 0 },
		HTTPClient: &http.Client{Transport: decipherTestTransport(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.Path == "/embed/testVideoID1":
				if embedCalls.Add(1) == 1 {
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`<script src="/s/player/p1/player_ias.vflset/en_US/base.js"></script>`))}, nil
				}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`<script src="/s/player/p2/player_ias.vflset/en_US/base.js"></script>`))}, nil
			case req.URL.Path == "/s/player/p1/player_ias.vflset/en_US/base.js":
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(syntheticEJSPlayer))}, nil
			case req.URL.Path == "/s/player/p2/player_ias.vflset/en_US/base.js":
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(syntheticEJSPlayerV2))}, nil
			case req.URL.Path == "/tv":
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"tv-visitor\"}}});"))}, nil
			case req.URL.Path == "/youtubei/v1/player":
				var body map[string]any
				require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
				sts := body["playbackContext"].(map[string]any)["contentPlaybackContext"].(map[string]any)["signatureTimestamp"].(float64)
				tag := "v1"
				if sts == 20790 {
					tag = "v2"
				}
				f := Format{ItagNo: 140, ContentLength: int64(len(payload)), LastModified: "1700000000", Cipher: makeCipher(tag)}
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(makePlayerJSON(f)))}, nil
			case req.URL.Path == "/watch":
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(makeWatchHTML()))}, nil
			case req.URL.Host == "media.example":
				if mediaCalls.Add(1) == 1 {
					// Initial request uses player p1; return 403 to trigger refresh.
					require.Equal(t, "/v1", req.URL.Path)
					require.Equal(t, "321cba", req.URL.Query().Get("n"))
					require.Equal(t, "edcba", req.URL.Query().Get("sig"))
					return makeStatusResponse(http.StatusForbidden), nil
				}
				// Refreshed request must have used player p2 matching sts 20790.
				require.Equal(t, "/v2", req.URL.Path)
				require.Equal(t, "v2_abc123", req.URL.Query().Get("n"))
				require.Equal(t, "v2_abcdef", req.URL.Query().Get("sig"))
				return makeRangeResponse(payload, req.Header.Get("Range")), nil
			default:
				t.Fatalf("unexpected request: %s", req.URL)
				return nil, nil
			}
		})},
	}

	video, err := client.GetVideoContext(context.Background(), "testVideoID1")
	require.NoError(t, err)

	r, size, err := client.GetStreamContext(context.Background(), video, &video.Formats[0])
	require.NoError(t, err)
	require.Equal(t, int64(len(payload)), size)
	got, err := io.ReadAll(r)
	require.NoError(t, err)
	require.NoError(t, r.Close())
	require.Equal(t, payload, got)
}

func TestDecipherBadPlayerReturnsError(t *testing.T) {
	client := Client{
		client: &WebClient,
		HTTPClient: &http.Client{Transport: decipherTestTransport(func(req *http.Request) (*http.Response, error) {
			var body string
			switch req.URL.Path {
			case "/embed/bad":
				body = `<script src="/s/player/bad/player_ias.vflset/en_US/base.js"></script>`
			case "/s/player/bad/player_ias.vflset/en_US/base.js":
				body = "not valid javascript {{{"
			default:
				t.Fatalf("unexpected request: %s", req.URL)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})},
	}

	_, err := client.GetStreamURLContext(context.Background(), &Video{ID: "bad"}, &Format{
		URL: "https://media.example/videoplayback?n=abc123",
	})
	require.Error(t, err)
}

func TestVideoMetadataFallbackFromWatchPage(t *testing.T) {
	watchHTML := `<html><script>var ytInitialPlayerResponse = {"playabilityStatus":{"status":"OK"},"videoDetails":{"videoId":"testVideoID1","title":"Watch Title","lengthSeconds":"999","channelId":"UC-watch","shortDescription":"Watch Description","viewCount":"12345","author":"Watch Author"},"microformat":{"playerMicroformatRenderer":{"publishDate":"2025-01-01T00:00:00Z","ownerProfileUrl":"http://www.youtube.com/@watchhandle"}},"captions":{"playerCaptionsTracklistRenderer":{"captionTracks":[{"baseUrl":"https://example.com/cap-watch","languageCode":"en"}]}},"streamingData":{"formats":[{"itag":18,"url":"https://media.example/watch18"}]}};</script></html>`

	t.Run("fills empty fields from watch page without replacing Formats or playerPath", func(t *testing.T) {
		tvResp := `{
			"playabilityStatus":{"status":"OK"},
			"videoDetails":{"videoId":"testVideoID1","channelId":"UC-tv","lengthSeconds":"273"},
			"streamingData":{"adaptiveFormats":[{"itag":140,"url":"https://media.example/tv140"}]}
		}`
		client := Client{
			client: &TVClient,
			HTTPClient: &http.Client{Transport: decipherTestTransport(func(req *http.Request) (*http.Response, error) {
				var body string
				switch req.URL.Path {
				case "/embed/testVideoID1":
					body = `<script src="/s/player/p1/player_ias.vflset/en_US/base.js"></script>`
				case "/s/player/p1/player_ias.vflset/en_US/base.js":
					body = syntheticEJSPlayer
				case "/tv":
					body = "\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"tv-visitor\"}}});"
				case "/youtubei/v1/player":
					body = tvResp
				case "/watch":
					body = watchHTML
				default:
					t.Fatalf("unexpected request: %s", req.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
			})},
		}

		v, err := client.GetVideoContext(context.Background(), "testVideoID1")
		require.NoError(t, err)
		require.Equal(t, "Watch Title", v.Title)
		require.Equal(t, "Watch Author", v.Author)
		require.Equal(t, "Watch Description", v.Description)
		require.Equal(t, 12345, v.Views)
		require.Equal(t, "@watchhandle", v.ChannelHandle)
		require.Len(t, v.CaptionTracks, 1)
		require.Equal(t, "en", v.CaptionTracks[0].LanguageCode)

		// Fields already set by player response must stay untouched.
		require.Equal(t, "UC-tv", v.ChannelID)
		require.Equal(t, 273*time.Second, v.Duration)
		require.Len(t, v.Formats, 1)
		require.Equal(t, 140, v.Formats[0].ItagNo)
		require.Equal(t, "/s/player/p1/player_ias.vflset/en_US/base.js", v.playerPath)
	})

	t.Run("does not overwrite fields already set by player response", func(t *testing.T) {
		playerResp := `{
			"playabilityStatus":{"status":"OK"},
			"videoDetails":{
				"videoId":"testVideoID1",
				"title":"Player Title",
				"lengthSeconds":"100",
				"channelId":"UC-player",
				"shortDescription":"Player Description",
				"viewCount":"999",
				"author":"Player Author"
			},
			"captions":{"playerCaptionsTracklistRenderer":{"captionTracks":[{"baseUrl":"https://example.com/cap-player","languageCode":"fr"}]}},
			"streamingData":{"adaptiveFormats":[{"itag":140,"url":"https://media.example/player140"}]}
		}`
		client := Client{
			client: &VisionOSClient,
			HTTPClient: &http.Client{Transport: decipherTestTransport(func(req *http.Request) (*http.Response, error) {
				var body string
				switch req.URL.Path {
				case "", "/":
					body = "\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"vis\"}}});"
				case "/youtubei/v1/player":
					body = playerResp
				case "/watch":
					body = watchHTML
				default:
					t.Fatalf("unexpected request: %s", req.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
			})},
		}

		v, err := client.GetVideoContext(context.Background(), "testVideoID1")
		require.NoError(t, err)
		require.Equal(t, "Player Title", v.Title)
		require.Equal(t, "Player Author", v.Author)
		require.Equal(t, "Player Description", v.Description)
		require.Equal(t, 999, v.Views)
		require.Equal(t, "UC-player", v.ChannelID)
		require.Equal(t, 100*time.Second, v.Duration)
		require.Len(t, v.CaptionTracks, 1)
		require.Equal(t, "fr", v.CaptionTracks[0].LanguageCode)
		require.Equal(t, 140, v.Formats[0].ItagNo)
	})
}

func TestTVClientGetPlaylistUsesAndroidAndPreservesTVForEntries(t *testing.T) {
	var browseClientName, playerClientName string
	client := Client{
		client: &TVClient,
		HTTPClient: &http.Client{Transport: decipherTestTransport(func(req *http.Request) (*http.Response, error) {
			var body string
			switch req.URL.Path {
			case "", "/":
				body = "\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"android-visitor\"}}});"
			case "/tv":
				body = "\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"tv-visitor\"}}});"
			case "/youtubei/v1/browse":
				var data innertubeRequest
				require.NoError(t, json.NewDecoder(req.Body).Decode(&data))
				browseClientName = data.Context.Client.ClientName
				body = `{
					"metadata": {"playlistHeaderRenderer": {"title": "TV Test Playlist"}},
					"contents": {"singleColumnBrowseResultsRenderer": {"tabs": [{"tabRenderer": {"content": {
						"sectionListRenderer": {"contents": [{"playlistVideoListRenderer": {"contents": [
							{"playlistVideoRenderer": {"videoId": "testVideoID1"}}
						]}}]}
					}}}]}}
				}`
			case "/embed/testVideoID1":
				body = `<script src="/s/player/p1/player_ias.vflset/en_US/base.js"></script>`
			case "/s/player/p1/player_ias.vflset/en_US/base.js":
				body = syntheticEJSPlayer
			case "/youtubei/v1/player":
				var data innertubeRequest
				require.NoError(t, json.NewDecoder(req.Body).Decode(&data))
				playerClientName = data.Context.Client.ClientName
				body = string(makePlayerJSON(Format{ItagNo: 140, URL: "https://media.example/v?itag=140"}))
			case "/watch":
				body = string(makeWatchHTML())
			default:
				t.Fatalf("unexpected request: %s", req.URL)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})},
	}

	pl, err := client.GetPlaylistContext(context.Background(), "PLOU2XLYxmsIJJVnHWmd1qfr0Caq4VZCu4")
	require.NoError(t, err)
	require.Equal(t, AndroidClient.Name, browseClientName)
	require.Len(t, pl.Videos, 1)
	require.Same(t, &TVClient, client.client)

	v, err := client.VideoFromPlaylistEntryContext(context.Background(), pl.Videos[0])
	require.NoError(t, err)
	require.Equal(t, TVClient.Name, playerClientName)
	require.Equal(t, "/s/player/p1/player_ias.vflset/en_US/base.js", v.playerPath)
}

func TestErrNotPlayableInEmbedUsesWatchPagePlayer(t *testing.T) {
	cipher := url.Values{
		"url": {"https://media.example/videoplayback?n=abc123&itag=140"},
		"s":   {"abcdef"},
		"sp":  {"sig"},
	}.Encode()

	makeUnplayableWatchHTML := func(scriptTag string) string {
		pr := playerResponseData{}
		pr.PlayabilityStatus.Status = "OK"
		pr.VideoDetails.VideoID = "testVideoID1"
		pr.StreamingData.AdaptiveFormats = []Format{{ItagNo: 140, Cipher: cipher}}
		b, err := json.Marshal(pr)
		require.NoError(t, err)
		return fmt.Sprintf(`<html>%s<script>var ytInitialPlayerResponse = %s;</script></html>`, scriptTag, string(b))
	}

	t.Run("uses watch page player p2 instead of TV embed player p1", func(t *testing.T) {
		watchHTML := makeUnplayableWatchHTML(`<script src="/s/player/p2/player_ias.vflset/en_US/base.js"></script>`)
		client := Client{
			client: &TVClient,
			HTTPClient: &http.Client{Transport: decipherTestTransport(func(req *http.Request) (*http.Response, error) {
				var body string
				switch req.URL.Path {
				case "/embed/testVideoID1":
					body = `<script src="/s/player/p1/player_ias.vflset/en_US/base.js"></script>`
				case "/s/player/p1/player_ias.vflset/en_US/base.js":
					body = syntheticEJSPlayer
				case "/s/player/p2/player_ias.vflset/en_US/base.js":
					body = syntheticEJSPlayerV2
				case "/tv":
					body = "\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"tv-visitor\"}}});"
				case "/youtubei/v1/player":
					body = `{"playabilityStatus":{"status":"UNPLAYABLE","playableInEmbed":false}}`
				case "/watch":
					body = watchHTML
				default:
					t.Fatalf("unexpected request: %s", req.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
			})},
		}

		v, err := client.GetVideoContext(context.Background(), "testVideoID1")
		require.NoError(t, err)
		require.Equal(t, "/s/player/p2/player_ias.vflset/en_US/base.js", v.playerPath)

		gotURL, err := client.GetStreamURLContext(context.Background(), v, &v.Formats[0])
		require.NoError(t, err)
		parsed, err := url.Parse(gotURL)
		require.NoError(t, err)
		require.Equal(t, "v2_abc123", parsed.Query().Get("n"))
		require.Equal(t, "v2_abcdef", parsed.Query().Get("sig"))
	})

	t.Run("clears stale playerPath when watch page has no base.js", func(t *testing.T) {
		watchHTML := makeUnplayableWatchHTML("")
		client := Client{
			client: &TVClient,
			HTTPClient: &http.Client{Transport: decipherTestTransport(func(req *http.Request) (*http.Response, error) {
				var body string
				switch req.URL.Path {
				case "/embed/testVideoID1":
					body = `<script src="/s/player/p1/player_ias.vflset/en_US/base.js"></script>`
				case "/s/player/p1/player_ias.vflset/en_US/base.js":
					body = syntheticEJSPlayer
				case "/tv":
					body = "\nytcfg.set({\"INNERTUBE_CONTEXT\":{\"client\":{\"visitorData\":\"tv-visitor\"}}});"
				case "/youtubei/v1/player":
					body = `{"playabilityStatus":{"status":"UNPLAYABLE","playableInEmbed":false}}`
				case "/watch":
					body = watchHTML
				default:
					t.Fatalf("unexpected request: %s", req.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
			})},
		}

		v, err := client.GetVideoContext(context.Background(), "testVideoID1")
		require.NoError(t, err)
		require.Empty(t, v.playerPath)
	})
}
