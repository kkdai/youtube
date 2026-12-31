package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	Size1Kb  = 1024
	Size1Mb  = Size1Kb * 1024
	Size2Mb  = Size1Mb * 2
	Size10Mb = Size1Mb * 10

	// maxMediaChunkSize is the largest googlevideo range that reliably succeeds.
	// Larger single ranges (and full-file GETs) are rejected with HTTP 403.
	maxMediaChunkSize = Size2Mb

	maxURLRefreshes = 3
	maxChunkRetries = 3

	playerParams = "CgIQBg=="
)

const ContentPlaybackNonceAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

var ErrNoFormat = errors.New("no video format provided")

// DefaultClient is the client used when none is specified. VisionOS serves
// full googlevideo streams without HTTP 403 on the tail.
var DefaultClient = VisionOSClient

// Client offers methods to download video metadata and video streams.
type Client struct {
	// HTTPClient can be used to set a custom HTTP client.
	// If not set, http.DefaultClient will be used
	HTTPClient *http.Client

	// PlayerParams is an optional opaque value sent in the params field of
	// Innertube Player API requests. An empty string preserves existing behavior.
	PlayerParams string

	// MaxRoutines to use when downloading a video.
	MaxRoutines int

	// ChunkSize to use when downloading videos in chunks. Default is Size2Mb.
	ChunkSize int64

	// playerCache caches the JavaScript code of a player response
	playerCache playerCache

	client *ClientInfo

	consentID string

	visitorId visitorIdCache

	signedIn bool
	session  tvSession

	nowFunc      func() time.Time
	retryBackoff func(attempt int) time.Duration
}

type visitorIdCache struct {
	value   string
	updated time.Time
}

func (c *Client) now() time.Time {
	if c.nowFunc != nil {
		return c.nowFunc()
	}
	return time.Now()
}

func (c *Client) isSignedInTV() bool {
	return c.signedIn && c.client != nil && c.client.Name == TVClient.Name
}

func (c *Client) assureClient() {
	if c.client == nil {
		c.client = &DefaultClient
	}
}

func (c *Client) assureConsentID() {
	if len(c.consentID) == 0 {
		c.consentID = strconv.Itoa(rand.IntN(899) + 100) //nolint:gosec
	}
}

// GetVideo fetches video metadata
func (c *Client) GetVideo(url string) (*Video, error) {
	return c.GetVideoContext(context.Background(), url)
}

// GetVideoContext fetches video metadata with a context
func (c *Client) GetVideoContext(ctx context.Context, url string) (*Video, error) {
	id, err := ExtractVideoID(url)
	if err != nil {
		return nil, fmt.Errorf("extractVideoID failed: %w", err)
	}

	return c.videoFromID(ctx, id)
}

func (c *Client) videoFromID(ctx context.Context, id string) (*Video, error) {
	c.assureClient()

	body, playerPath, err := c.videoDataByInnertubeWithPlayer(ctx, id)
	if err != nil {
		return nil, err
	}

	v := Video{
		ID:         id,
		playerPath: playerPath,
	}

	// return early if all good
	if err = v.parseVideoInfo(body); err == nil {
		//We still need to get additional informations about the video from the HTML page
		videoFromHtml := Video{ID: id}
		html, err := c.fetchWatchPage(ctx, id)
		if err != nil {
			return nil, err
		}

		err = videoFromHtml.parseVideoPage(html)
		if err != nil {
			return nil, err
		}
		v.PublishDate = videoFromHtml.PublishDate
		v.Thumbnails = preferLargerThumbnails(v.Thumbnails, videoFromHtml.Thumbnails)
		fillEmptyVideoMetadata(&v, &videoFromHtml)

		return &v, nil
	}

	// If the uploader has disabled embedding the video on other sites, parse video page
	if errors.Is(err, ErrNotPlayableInEmbed) {
		// additional parameters are required to access clips with sensitiv content
		html, err := c.fetchWatchPage(ctx, id)
		if err != nil {
			return nil, err
		}

		v.playerPath = string(basejsPattern.Find(html))
		return &v, v.parseVideoPage(html)
	}

	// If the uploader marked the video as inappropriate for some ages, use embed player
	if errors.Is(err, ErrLoginRequired) {
		// Use a copy, so that later requests of this client still use its own client type
		embedded := *c
		embedded.client = &EmbeddedClient
		v.playerPath = ""

		bodyEmbed, errEmbed := embedded.videoDataByInnertube(ctx, id)
		if errEmbed == nil {
			errEmbed = v.parseVideoInfo(bodyEmbed)
		}

		if errEmbed == nil {
			return &v, nil
		}

		// private video clearly not age-restricted and thus should be explicit
		if errEmbed == ErrVideoPrivate {
			return &v, errEmbed
		}

		// wrapping error so its clear whats happened
		return &v, fmt.Errorf("can't bypass age restriction: %w", errEmbed)
	}

	// undefined error
	return &v, err
}

func (c *Client) fetchWatchPage(ctx context.Context, id string) ([]byte, error) {
	watchClient := c
	if c.client != nil && c.client.Name == TVClient.Name {
		// YouTube redirects /watch with the TV Safari user agent to /supported_browsers.
		cp := *c
		cp.client = &VisionOSClient
		watchClient = &cp
	}
	return watchClient.httpGetBodyBytes(ctx, "https://www.youtube.com/watch?v="+id+"&bpctr=9999999999&has_verified=1")
}

func fillEmptyVideoMetadata(v, src *Video) {
	if v.Title == "" {
		v.Title = src.Title
	}
	if v.Description == "" {
		v.Description = src.Description
	}
	if v.Author == "" {
		v.Author = src.Author
	}
	if v.ChannelID == "" {
		v.ChannelID = src.ChannelID
	}
	if v.ChannelHandle == "" {
		v.ChannelHandle = src.ChannelHandle
	}
	if v.Views == 0 {
		v.Views = src.Views
	}
	if v.Duration == 0 {
		v.Duration = src.Duration
	}
	if len(v.CaptionTracks) == 0 {
		v.CaptionTracks = src.CaptionTracks
	}
	if !v.IsLiveNow {
		v.IsLiveNow = src.IsLiveNow
	}
}

type innertubeRequest struct {
	VideoID         string            `json:"videoId,omitempty"`
	BrowseID        string            `json:"browseId,omitempty"`
	Continuation    string            `json:"continuation,omitempty"`
	Context         inntertubeContext `json:"context"`
	PlaybackContext *playbackContext  `json:"playbackContext,omitempty"`
	ContentCheckOK  bool              `json:"contentCheckOk,omitempty"`
	RacyCheckOk     bool              `json:"racyCheckOk,omitempty"`
	Params          string            `json:"params"`
}

type playbackContext struct {
	ContentPlaybackContext contentPlaybackContext `json:"contentPlaybackContext"`
}

type contentPlaybackContext struct {
	HTML5Preference    string `json:"html5Preference"`
	SignatureTimestamp int    `json:"signatureTimestamp,omitempty"`
}

type inntertubeContext struct {
	Client innertubeClient `json:"client"`
}

type innertubeClient struct {
	HL                string `json:"hl"`
	GL                string `json:"gl"`
	ClientName        string `json:"clientName"`
	ClientVersion     string `json:"clientVersion"`
	AndroidSDKVersion int    `json:"androidSDKVersion,omitempty"`
	UserAgent         string `json:"userAgent,omitempty"`
	TimeZone          string `json:"timeZone"`
	UTCOffset         int    `json:"utcOffsetMinutes"`
	DeviceModel       string `json:"deviceModel,omitempty"`
	VisitorData       string `json:"visitorData,omitempty"`
	DeviceMake        string `json:"deviceMake,omitempty"`
	OSName            string `json:"osName,omitempty"`
	OSVersion         string `json:"osVersion,omitempty"`
}

// client info for the innertube API
type ClientInfo struct {
	Name           string
	Key            string
	Version        string
	UserAgent      string
	AndroidVersion int
	DeviceModel    string
	DeviceMake     string
	OSName         string
	OSVersion      string
}

var (
	// WebClient, better to use Android client but go ahead.
	WebClient = ClientInfo{
		Name:      "WEB",
		Version:   "2.20220801.00.00",
		Key:       "AIzaSyAO_FJ2SlqU8Q4STEHLGCilw_Y9_11qcW8",
		UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/91.0.4472.124 Safari/537.36",
	}

	// AndroidClient, download go brrrrrr.
	AndroidClient = ClientInfo{
		Name:      "ANDROID",
		Version:   "20.10.38",
		Key:       "AIzaSyA8eiZmM1FaDVjRy-df2KTyQ_vz_yYM39w",
		UserAgent: "com.google.android.youtube/20.10.38 (Linux; U; Android 11) gzip",
		// androidVersion removed to avoid PoToken requirement (android_sdkless variant)
	}

	// IOSClient Client based brrrr.
	IOSClient = ClientInfo{
		Name:        "IOS",
		Version:     "19.45.4",
		Key:         "AIzaSyAO_FJ2SlqU8Q4STEHLGCilw_Y9_11qcW8",
		UserAgent:   "com.google.ios.youtube/19.45.4 (iPhone16,2; U; CPU iOS 18_1_0 like Mac OS X;)",
		DeviceModel: "iPhone16,2",
	}

	// EmbeddedClient, not really tested.
	EmbeddedClient = ClientInfo{
		Name:      "WEB_EMBEDDED_PLAYER",
		Version:   "1.19700101",
		Key:       "AIzaSyAO_FJ2SlqU8Q4STEHLGCilw_Y9_11qcW8", // seems like same key works for both clients
		UserAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/91.0.4472.124 Safari/537.36",
	}

	AndroidVRClient = ClientInfo{
		Name:      "ANDROID_VR",
		Version:   "1.65.10", //"7.20260114.12.00",
		Key:       "",
		UserAgent: "com.google.android.apps.youtube.vr.oculus/1.65.10 (Linux; U; Android 12L; eureka-user Build/SQ3A.220605.009.A1) gzip",
	}

	VisionOSClient = ClientInfo{
		Name:        "VISIONOS",
		Version:     "1.02",
		DeviceModel: "RealityDevice17,1",
		UserAgent:   "Mozilla/5.0 (Macintosh; Intel Mac OS X 15_7_3) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15",
	}

	// TVClient serves encrypted stream URLs. The first download in a process
	// preprocesses the player script, taking several seconds of CPU and
	// temporarily up to about 2 GB of memory; subsequent downloads reuse it.
	TVClient = ClientInfo{
		Name:        "TVHTML5",
		Version:     "5.20260707",
		DeviceMake:  "Samsung",
		DeviceModel: "UKS9800",
		OSName:      "Tizen",
		OSVersion:   "2.4.0",
		UserAgent:   "Mozilla/5.0 (SMART-TV; Linux; Tizen 2.4.0) AppleWebKit/538.1 (KHTML, like Gecko) Version/2.4.0 TV Safari/538.1",
	}
)

func (c *Client) videoDataByInnertube(ctx context.Context, id string) ([]byte, error) {
	body, _, err := c.videoDataByInnertubeWithPlayer(ctx, id)
	return body, err
}

func (c *Client) videoDataByInnertubeWithPlayer(ctx context.Context, id string) ([]byte, string, error) {
	var (
		sts        int
		playerPath string
	)
	if c.client.Name == TVClient.Name {
		if c.isSignedInTV() {
			if _, err := c.getVisitorId(ctx); err != nil {
				return nil, "", err
			}
		}
		var (
			cfg playerConfig
			err error
		)
		playerPath, cfg, err = c.getPlayerConfigWithPath(ctx, id)
		if err != nil {
			return nil, "", err
		}
		sts, err = extractSignatureTimestamp(cfg)
		if err != nil {
			return nil, "", err
		}
	}

	data := innertubeRequest{
		VideoID:        id,
		Context:        prepareInnertubeContext(*c.client),
		ContentCheckOK: true,
		RacyCheckOk:    true,
		Params:         c.PlayerParams,
		PlaybackContext: &playbackContext{
			ContentPlaybackContext: contentPlaybackContext{
				HTML5Preference:    "HTML5_PREF_WANTS",
				SignatureTimestamp: sts,
			},
		},
	}

	body, err := c.httpPostBodyBytes(ctx, "https://www.youtube.com/youtubei/v1/player?key="+c.client.Key, data)
	return body, playerPath, err
}

func randString(alphabet string, sz int) string {
	var buf strings.Builder
	buf.Grow(sz)
	for range sz {
		buf.WriteByte(alphabet[rand.IntN(len(alphabet))])
	}
	return buf.String()
}

func randomVisitorData(countryCode string) string {
	// ProtoBuilder writes into a bytes.Buffer, which never returns an error.
	var pbE2 ProtoBuilder

	_ = pbE2.String(2, "")
	_ = pbE2.Varint(4, int64(rand.IntN(255)+1))

	var pbE ProtoBuilder
	_ = pbE.String(1, countryCode)
	_ = pbE.Bytes(2, pbE2.ToBytes())

	var pb ProtoBuilder
	_ = pb.String(1, randString(ContentPlaybackNonceAlphabet, 11))
	_ = pb.Varint(5, time.Now().Unix()-int64(rand.IntN(600000)))
	_ = pb.Bytes(6, pbE.ToBytes())

	return pb.ToURLEncodedBase64()
}

func prepareInnertubeContext(clientInfo ClientInfo) inntertubeContext {
	return inntertubeContext{
		Client: innertubeClient{
			HL:                "en",
			GL:                "US",
			TimeZone:          "UTC",
			DeviceModel:       clientInfo.DeviceModel,
			ClientName:        clientInfo.Name,
			ClientVersion:     clientInfo.Version,
			AndroidSDKVersion: clientInfo.AndroidVersion,
			UserAgent:         clientInfo.UserAgent,
			VisitorData:       randomVisitorData("US"),
			DeviceMake:        clientInfo.DeviceMake,
			OSName:            clientInfo.OSName,
			OSVersion:         clientInfo.OSVersion,
		},
	}
}

func prepareInnertubePlaylistData(ID string, continuation bool, clientInfo ClientInfo) innertubeRequest {
	context := prepareInnertubeContext(clientInfo)

	if continuation {
		return innertubeRequest{
			Context:        context,
			Continuation:   ID,
			ContentCheckOK: true,
			RacyCheckOk:    true,
			Params:         playerParams,
		}
	}

	return innertubeRequest{
		Context:        context,
		BrowseID:       "VL" + ID,
		ContentCheckOK: true,
		RacyCheckOk:    true,
		Params:         playerParams,
	}
}

// GetPlaylist fetches playlist metadata
func (c *Client) GetPlaylist(url string) (*Playlist, error) {
	return c.GetPlaylistContext(context.Background(), url)
}

// GetPlaylistContext fetches playlist metadata, with a context, along with a list of Videos, and some basic information
// for these videos. Playlist entries cannot be downloaded, as they lack all the required metadata, but
// can be used to enumerate all IDs, Authors, Titles, etc.
func (c *Client) GetPlaylistContext(ctx context.Context, url string) (*Playlist, error) {
	c.assureClient()

	id, err := ExtractPlaylistID(url)
	if err != nil {
		return nil, fmt.Errorf("extractPlaylistID failed: %w", err)
	}

	playlistClient := c
	if c.client.Name == VisionOSClient.Name || c.client.Name == TVClient.Name {
		// VisionOS includes unavailable ([Private]/[Deleted]) entries and TVHTML5
		// fails with HTTP 500 on playlist browse; use a copy with AndroidClient.
		cp := *c
		cp.client = &AndroidClient
		if c.signedIn {
			cp.signedIn = false
			cp.visitorId = visitorIdCache{}
			cp.session = tvSession{}
		}
		playlistClient = &cp
		defer func() {
			c.consentID = cp.consentID
			if !c.signedIn {
				c.visitorId = cp.visitorId
			}
		}()
	}

	data := prepareInnertubePlaylistData(id, false, *playlistClient.client)
	body, err := playlistClient.httpPostBodyBytes(ctx, "https://www.youtube.com/youtubei/v1/browse?key="+playlistClient.client.Key, data)
	if err != nil {
		return nil, err
	}

	p := &Playlist{ID: id}
	return p, p.parsePlaylistInfo(ctx, playlistClient, body)
}

func (c *Client) VideoFromPlaylistEntry(entry *PlaylistEntry) (*Video, error) {
	return c.videoFromID(context.Background(), entry.ID)
}

func (c *Client) VideoFromPlaylistEntryContext(ctx context.Context, entry *PlaylistEntry) (*Video, error) {
	return c.videoFromID(ctx, entry.ID)
}

// GetStream returns the stream and the total size for a specific format
func (c *Client) GetStream(video *Video, format *Format) (io.ReadCloser, int64, error) {
	return c.GetStreamContext(context.Background(), video, format)
}

// GetStreamContext returns the stream and the total size for a specific format with a context.
func (c *Client) GetStreamContext(ctx context.Context, video *Video, format *Format) (io.ReadCloser, int64, error) {
	streamURL, err := c.GetStreamURLContext(ctx, video, format)
	if err != nil {
		return nil, 0, err
	}

	c.assureClient()
	c.assureConsentID()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, streamURL, nil)
	if err != nil {
		return nil, 0, err
	}

	r, w := io.Pipe()
	contentLength := format.ContentLength
	if contentLength == 0 {
		contentLength = c.probeContentLength(req)
	}

	if contentLength == 0 {
		// some videos don't have length information
		contentLength = c.downloadOnce(req, w, format)
	} else {
		// Use a private copy for background goroutines so concurrent calls on
		// the caller's Client (e.g. GetVideo) cannot race with URL refreshes.
		streamClient := *c
		var refreshFn func(context.Context) (string, error)
		if video != nil && video.ID != "" {
			videoID := video.ID
			origFormat := *format
			refreshFn = func(rctx context.Context) (string, error) {
				return streamClient.refreshStreamURL(rctx, videoID, &origFormat)
			}
		}
		// we have length information, let's download by chunks!
		streamClient.downloadChunked(ctx, streamURL, w, contentLength, refreshFn)
	}

	return r, contentLength, nil
}

func (c *Client) downloadOnce(req *http.Request, w *io.PipeWriter, _ *Format) int64 {
	resp, err := c.httpDo(req)
	if err != nil {
		w.CloseWithError(err) //nolint:errcheck
		return 0
	}

	go func() {
		defer resp.Body.Close()
		_, err := io.Copy(w, resp.Body)
		if err == nil {
			w.Close()
		} else {
			w.CloseWithError(err) //nolint:errcheck
		}
	}()

	contentLength := resp.Header.Get("Content-Length")
	length, _ := strconv.ParseInt(contentLength, 10, 64)

	return length
}

func (c *Client) getChunkSize() int64 {
	size := int64(Size2Mb)
	if c.ChunkSize > 0 {
		size = c.ChunkSize
	}
	if size > maxMediaChunkSize {
		return maxMediaChunkSize
	}

	return size
}

func (c *Client) getMaxRoutines(limit int) int {
	routines := 10

	if c.MaxRoutines > 0 {
		routines = c.MaxRoutines
	}

	if limit > 0 && routines > limit {
		routines = limit
	}

	return routines
}

func (c *Client) downloadChunked(
	ctx context.Context,
	initialURL string,
	w *io.PipeWriter,
	contentLength int64,
	refreshFn func(context.Context) (string, error),
) {
	chunks := getChunks(contentLength, c.getChunkSize())
	maxRoutines := c.getMaxRoutines(len(chunks))

	cancelCtx, cancel := context.WithCancel(ctx)
	abort := func(err error) {
		w.CloseWithError(err)
		cancel()
	}

	state := &streamURLState{url: initialURL}
	currentChunk := atomic.Uint32{}
	for range maxRoutines {
		go func() {
			for {
				chunkIndex := int(currentChunk.Add(1)) - 1
				if chunkIndex >= len(chunks) {
					// no more chunks
					return
				}

				chunk := &chunks[chunkIndex]
				err := c.downloadChunkWithRetry(cancelCtx, state, refreshFn, chunk)
				close(chunk.data)

				if err != nil {
					abort(err)
					return
				}
			}
		}()
	}

	go func() {
		// copy chunks into the PipeWriter
		for i := range chunks {
			select {
			case <-cancelCtx.Done():
				abort(cancelCtx.Err())
				return
			case data, ok := <-chunks[i].data:
				if !ok {
					return
				}
				_, err := io.Copy(w, bytes.NewBuffer(data))
				if err != nil {
					abort(err)
					return
				}
			}
		}

		// everything succeeded
		w.Close()
	}()
}

// GetStreamURL returns the url for a specific format
func (c *Client) GetStreamURL(video *Video, format *Format) (string, error) {
	return c.GetStreamURLContext(context.Background(), video, format)
}

// GetStreamURLContext returns the url for a specific format with a context
func (c *Client) GetStreamURLContext(ctx context.Context, video *Video, format *Format) (string, error) {
	if format == nil {
		return "", ErrNoFormat
	}

	c.assureClient()

	var videoID, playerPath string
	if video != nil {
		videoID = video.ID
		playerPath = video.playerPath
	}

	if format.URL != "" {
		if c.client.AndroidVersion > 0 {
			return format.URL, nil
		}

		return c.unThrottle(ctx, videoID, playerPath, format.URL)
	}

	// TODO: check rest of this function, is it redundant?

	cipher := format.Cipher
	if cipher == "" {
		return "", ErrCipherNotFound
	}

	uri, err := c.decipherURL(ctx, videoID, playerPath, cipher)
	if err != nil {
		return "", err
	}

	return uri, err
}

// SetCookiesFromFile loads YouTube login cookies from a Netscape-format cookie
// file into a cookie jar, replaces HTTPClient with a copy using that jar, and
// switches the Client to sign in with TVClient. Only cookies for youtube.com
// (and its subdomains) are loaded; the file must contain LOGIN_INFO and at
// least one SAPISID cookie for https://www.youtube.com/.
//
// Because TVClient serves encrypted stream URLs, the first download in a
// process preprocesses the player script, taking several seconds of CPU and
// temporarily up to about 2 GB of memory; subsequent downloads reuse it.
func (c *Client) SetCookiesFromFile(path string) error {
	jar, err := readCookies(path)
	if err != nil {
		return err
	}
	if err := validateYouTubeLoginJar(jar); err != nil {
		return err
	}

	var httpClient http.Client
	if c.HTTPClient != nil {
		httpClient = *c.HTTPClient
	}
	httpClient.Jar = jar
	prevCheckRedirect := httpClient.CheckRedirect
	httpClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !isYouTubeAuthTarget(req.URL) {
			stripAuthHeaders(req.Header)
		}
		if prevCheckRedirect != nil {
			return prevCheckRedirect(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	c.HTTPClient = &httpClient
	c.client = &TVClient
	c.signedIn = true
	c.visitorId = visitorIdCache{}
	c.session = tvSession{}

	return nil
}

// httpDo sends an HTTP request and returns an HTTP response.
func (c *Client) httpDo(req *http.Request) (*http.Response, error) {
	client := c.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}

	req.Header.Set("User-Agent", c.client.UserAgent)
	if req.Header.Get("Origin") == "" {
		req.Header.Set("Origin", "https://youtube.com")
	}
	req.Header.Set("Sec-Fetch-Mode", "navigate")

	c.assureConsentID()

	req.AddCookie(&http.Cookie{
		Name:   "CONSENT",
		Value:  "YES+cb.20210328-17-p0.en+FX+" + c.consentID,
		Path:   "/",
		Domain: ".youtube.com",
	})

	res, err := client.Do(req)
	if isRateLimitRedirect(err) {
		err = fmt.Errorf("%w: %w", ErrRateLimited, err)
	}

	log := slog.With("method", req.Method, "url", req.URL)

	if err == nil && !isDownloadStatusOK(res.StatusCode) {
		err = ErrUnexpectedStatusCode(res.StatusCode)
		res.Body.Close()
		res = nil
	}

	if err != nil {
		log.Debug("HTTP request failed", "error", err)
	} else {
		log.Debug("HTTP request succeeded", "status", res.Status)
	}

	return res, err
}

// isRateLimitRedirect reports whether YouTube redirected the request to Google's
// "unusual traffic" page (https://www.google.com/sorry/...), e.g. until the
// HTTP client stopped after too many redirects.
func isRateLimitRedirect(err error) bool {
	var urlErr *url.Error
	return errors.As(err, &urlErr) && strings.Contains(urlErr.URL, "google.com/sorry")
}

// httpGet does a HTTP GET request, checks the response to be a 200 OK and returns it
func (c *Client) httpGet(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	resp, err := c.httpDo(req)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, ErrUnexpectedStatusCode(resp.StatusCode)
	}

	return resp, nil
}

// httpGetBodyBytes reads the whole HTTP body and returns it
func (c *Client) httpGetBodyBytes(ctx context.Context, url string) ([]byte, error) {
	resp, err := c.httpGet(ctx, url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	return io.ReadAll(resp.Body)
}

// httpPost does a HTTP POST request with a body, checks the response to be a 200 OK and returns it
func (c *Client) httpPost(ctx context.Context, url string, body any) (*http.Response, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}

	clientName := "3"
	if c.client.Name == TVClient.Name {
		clientName = "7"
	}
	req.Header.Set("X-Youtube-Client-Name", clientName)
	req.Header.Set("X-Youtube-Client-Version", c.client.Version)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")

	if xgoogvisitorid, err := c.getVisitorId(ctx); err != nil {
		return nil, err
	} else {
		req.Header.Set("x-goog-visitor-id", xgoogvisitorid)
	}

	if c.isSignedInTV() && isYouTubeAuthTarget(req.URL) {
		var jar http.CookieJar
		if c.HTTPClient != nil {
			jar = c.HTTPClient.Jar
		}
		applyCookieAuthHeaders(req.Header, jar, c.session, youtubeOrigin, c.now())
	}

	resp, err := c.httpDo(req)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, ErrUnexpectedStatusCode(resp.StatusCode)
	}

	return resp, nil
}

var VisitorIdMaxAge = 10 * time.Hour

func (c *Client) getVisitorId(ctx context.Context) (string, error) {
	var err error
	if c.visitorId.value == "" || c.now().Sub(c.visitorId.updated) > VisitorIdMaxAge || (c.isSignedInTV() && !c.session.loggedIn) {
		err = c.refreshVisitorId(ctx)
	}

	return c.visitorId.value, err
}

func (c *Client) refreshVisitorId(ctx context.Context) error {
	const sep = "\nytcfg.set("

	visitorURL := "https://www.youtube.com"
	if c.client != nil && c.client.Name == TVClient.Name {
		visitorURL = "https://www.youtube.com/tv"
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, visitorURL, nil)
	if err != nil {
		return err
	}

	resp, err := c.httpDo(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	_, data1, found := strings.Cut(string(data), sep)
	if !found {
		if c.isSignedInTV() {
			c.visitorId = visitorIdCache{}
			c.session = tvSession{}
			return errors.New("unable to read the sign-in state from YouTube")
		}
		return err
	}
	var value struct {
		InnertubeContext struct {
			Client struct {
				VisitorData string
			}
		} `json:"INNERTUBE_CONTEXT"`
		VisitorData        string          `json:"VISITOR_DATA"`
		LoggedIn           *bool           `json:"LOGGED_IN"`
		SessionIndex       json.RawMessage `json:"SESSION_INDEX"`
		DataSyncID         string          `json:"DATASYNC_ID"`
		UserSessionID      string          `json:"USER_SESSION_ID"`
		DelegatedSessionID string          `json:"DELEGATED_SESSION_ID"`
	}
	if err := json.NewDecoder(strings.NewReader(data1)).Decode(&value); err != nil {
		return err
	}

	rawVisitorData := value.InnertubeContext.Client.VisitorData
	if rawVisitorData == "" {
		rawVisitorData = value.VisitorData
	}
	visitorData, err := url.PathUnescape(rawVisitorData)
	if err != nil {
		return err
	}

	if c.isSignedInTV() {
		if value.LoggedIn == nil {
			c.visitorId = visitorIdCache{}
			c.session = tvSession{}
			return errors.New("unable to read the sign-in state from YouTube")
		}
		if !*value.LoggedIn {
			c.visitorId = visitorIdCache{}
			c.session = tvSession{}
			return ErrCookiesNotSignedIn
		}
		delegated, user := parseDataSyncID(value.DataSyncID)
		if value.DelegatedSessionID != "" {
			delegated = value.DelegatedSessionID
		}
		if value.UserSessionID != "" {
			user = value.UserSessionID
		}
		idx, hasIdx := parseSessionIndex(value.SessionIndex)
		c.session = tvSession{
			loggedIn:           true,
			sessionIndex:       idx,
			hasSessionIndex:    hasIdx,
			userSessionID:      user,
			delegatedSessionID: delegated,
		}
	}

	c.visitorId.value = visitorData
	c.visitorId.updated = c.now()
	return nil
}

// httpPostBodyBytes reads the whole HTTP body and returns it
func (c *Client) httpPostBodyBytes(ctx context.Context, url string, body any) ([]byte, error) {
	resp, err := c.httpPost(ctx, url, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	return io.ReadAll(resp.Body)
}

// downloadChunk writes the response data into the data channel of the chunk.
// Downloading in multiple chunks is much faster:
// https://github.com/kkdai/youtube/pull/190
func isDownloadStatusOK(code int) bool {
	return code == http.StatusOK || code == http.StatusPartialContent
}

func (c *Client) probeContentLength(req *http.Request) int64 {
	probe := req.Clone(req.Context())
	probe.Header.Set("Range", "bytes=0-0")

	resp, err := c.httpDo(probe)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if cr := resp.Header.Get("Content-Range"); cr != "" {
		if i := strings.LastIndex(cr, "/"); i >= 0 && i+1 < len(cr) {
			n, err := strconv.ParseInt(cr[i+1:], 10, 64)
			if err == nil {
				return n
			}
		}
	}

	return 0
}

func (c *Client) downloadChunk(req *http.Request, chunk *chunk) error {
	// Use the HTTP Range header instead of rewriting the signed query string.
	// Re-encoding videoplayback URLs can invalidate signatures and trigger 403.
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", chunk.start, chunk.end))

	resp, err := c.httpDo(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if !isDownloadStatusOK(resp.StatusCode) {
		return ErrUnexpectedStatusCode(resp.StatusCode)
	}

	expected := int(chunk.end-chunk.start) + 1
	data, err := io.ReadAll(resp.Body)
	n := len(data)

	if err != nil {
		return err
	}

	if n != expected {
		return fmt.Errorf("chunk at offset %d has invalid size: expected=%d actual=%d", chunk.start, expected, n)
	}

	chunk.data <- data

	return nil
}
