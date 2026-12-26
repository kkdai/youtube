// Package ciblock detects YouTube IP blocks on CI runners so integration tests
// can skip instead of failing on runner-level blocks.
//
// Control probes intentionally issue direct HTTP requests rather than calling
// package youtube: if the library itself breaks, independent probes still
// succeed and integration tests remain red. This also avoids an import cycle
// with in-package youtube tests.
package ciblock

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	defaultMaxProbes = 3
	defaultTimeout   = 12 * time.Second
	defaultPlaylist  = "PL59FEE129ADFF2B12"
	errBotCheckMsg   = "youtube requires a sign-in to confirm you're not a bot"
)

type clientSpec struct {
	name        string
	key         string
	version     string
	userAgent   string
	deviceModel string
}

var (
	visionOSProbeClient = clientSpec{
		name:        "VISIONOS",
		version:     "1.02",
		deviceModel: "RealityDevice17,1",
		userAgent:   "Mozilla/5.0 (Macintosh; Intel Mac OS X 15_7_3) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15",
	}
	androidProbeClient = clientSpec{
		name:      "ANDROID",
		version:   "20.10.38",
		key:       "AIzaSyA8eiZmM1FaDVjRy-df2KTyQ_vz_yYM39w",
		userAgent: "com.google.android.youtube/20.10.38 (Linux; U; Android 11) gzip",
	}
	webProbeClient = clientSpec{
		name:      "WEB",
		version:   "2.20220801.00.00",
		key:       "AIzaSyAO_FJ2SlqU8Q4STEHLGCilw_Y9_11qcW8",
		userAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/91.0.4472.124 Safari/537.36",
	}
	embeddedProbeClient = clientSpec{
		name:      "WEB_EMBEDDED_PLAYER",
		version:   "1.19700101",
		key:       "AIzaSyAO_FJ2SlqU8Q4STEHLGCilw_Y9_11qcW8",
		userAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/91.0.4472.124 Safari/537.36",
	}

	defaultClients = []clientSpec{
		visionOSProbeClient,
		androidProbeClient,
		webProbeClient,
		embeddedProbeClient,
	}
	defaultVideos = []string{"rFejpH_tAHM", "ezfPHVOf-NE"}
	defaultProber = newProber()
	watchPlayerRe = regexp.MustCompile(`var ytInitialPlayerResponse\s*=\s*(\{.+?\});`)
)

// SkipIfBlocked skips t when err indicates YouTube blocked or rate-limited this machine.
func SkipIfBlocked(t testing.TB, err error) {
	t.Helper()
	if skip, reason := defaultProber.shouldSkip(err); skip {
		t.Skipf("skipping: %s", reason)
	}
}

// SkipIfKnownBlock skips t only on explicit bot-check or rate-limit (429) errors,
// without running 403/UNPLAYABLE cross-client probes (used for playlist control tests).
func SkipIfKnownBlock(t testing.TB, err error) {
	t.Helper()
	if skip, reason := defaultProber.shouldSkipKnown(err); skip {
		t.Skipf("skipping: %s", reason)
	}
}

// IsKnownBlockError reports errors that always skip (bot check, rate limit, HTTP 429).
func IsKnownBlockError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, errBotCheckMsg) ||
		strings.Contains(msg, "youtube rate limited the requests") ||
		strings.Contains(msg, "unexpected status code: 429")
}

// IsBlockLikeError reports errors that look like a CI IP block (HTTP 403 or
// UNPLAYABLE / Video unavailable) and warrant cross-client probing in CI.
func IsBlockLikeError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "unexpected status code: 403") ||
		strings.Contains(msg, "status: UNPLAYABLE, reason: Video unavailable")
}

type prober struct {
	clients       []clientSpec
	videos        []string
	playlistID    string
	maxProbes     int
	timeout       time.Duration
	transport     http.RoundTripper
	stdout        io.Writer
	isCI          func() bool
	probeVideo    func(ctx context.Context, client clientSpec, videoID string) error
	probePlaylist func(ctx context.Context, playlistID string) error

	mu          sync.Mutex
	blocked     bool
	blockReason string
	annotated   bool
	probes      int
}

func newProber() *prober {
	return &prober{
		clients:    defaultClients,
		videos:     defaultVideos,
		playlistID: defaultPlaylist,
		maxProbes:  defaultMaxProbes,
		timeout:    defaultTimeout,
		stdout:     os.Stdout,
		isCI:       func() bool { return os.Getenv("GITHUB_ACTIONS") == "true" },
	}
}

func (p *prober) emitAnnotationOnce(msg string) {
	if !p.isCI() {
		return
	}
	p.mu.Lock()
	if p.annotated {
		p.mu.Unlock()
		return
	}
	p.annotated = true
	p.mu.Unlock()

	fmt.Fprintf(p.stdout, "::warning title=YouTube integration tests skipped::%s\n", escapeAnnotation(msg))
}

func escapeAnnotation(s string) string {
	r := strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A")
	return r.Replace(s)
}

func knownBlockSummary(err error) string {
	if strings.Contains(err.Error(), errBotCheckMsg) {
		return "YouTube requested sign-in to confirm not a bot"
	}
	return "YouTube rate-limited requests (HTTP 429 or sorry redirect)"
}

func blockLikeSummary(err error) string {
	if strings.Contains(err.Error(), "unexpected status code: 403") {
		return "HTTP 403"
	}
	return "UNPLAYABLE (Video unavailable)"
}

func (p *prober) shouldSkipKnown(err error) (bool, string) {
	if !IsKnownBlockError(err) {
		return false, ""
	}
	summary := knownBlockSummary(err)
	p.emitAnnotationOnce(summary + "; integration tests were skipped on this CI runner.")
	return true, summary
}

func (p *prober) shouldSkip(err error) (bool, string) {
	if err == nil {
		return false, ""
	}
	if skip, reason := p.shouldSkipKnown(err); skip {
		return true, reason
	}
	if !p.isCI() || !IsBlockLikeError(err) {
		return false, ""
	}

	p.mu.Lock()
	if p.blocked {
		reason := p.blockReason
		p.mu.Unlock()
		return true, reason
	}
	if p.probes >= p.maxProbes {
		p.mu.Unlock()
		return false, ""
	}
	p.probes++
	p.mu.Unlock()

	if !p.confirmBlocked() {
		return false, ""
	}

	reason := fmt.Sprintf("CI runner blocked by YouTube (%s)", blockLikeSummary(err))

	p.mu.Lock()
	if !p.blocked {
		p.blocked = true
		p.blockReason = reason
	}
	reason = p.blockReason
	p.mu.Unlock()

	p.emitAnnotationOnce(reason + "; all probe clients failed while playlist browse succeeded.")

	return true, reason
}

func (p *prober) confirmBlocked() bool {
	ctx, cancel := context.WithTimeout(context.Background(), p.timeout)
	defer cancel()

	probeVideo, probePlaylist := p.probeVideo, p.probePlaylist
	if probeVideo == nil || probePlaylist == nil {
		hc := &http.Client{Transport: p.transport, Timeout: p.timeout}
		visitorID := fetchVisitorID(ctx, hc, visionOSProbeClient.userAgent)
		if probeVideo == nil {
			probeVideo = func(ctx context.Context, c clientSpec, vid string) error {
				return defaultProbeVideo(ctx, hc, visitorID, c, vid)
			}
		}
		if probePlaylist == nil {
			probePlaylist = func(ctx context.Context, plID string) error {
				return defaultProbePlaylist(ctx, hc, visitorID, plID)
			}
		}
	}

	type result struct {
		isPlaylist bool
		err        error
	}

	total := len(p.clients)*len(p.videos) + 1
	results := make(chan result, total)

	var wg sync.WaitGroup
	wg.Add(total)

	go func() {
		defer wg.Done()
		results <- result{isPlaylist: true, err: probePlaylist(ctx, p.playlistID)}
	}()

	for _, c := range p.clients {
		for _, v := range p.videos {
			go func(cs clientSpec, vid string) {
				defer wg.Done()
				results <- result{err: probeVideo(ctx, cs, vid)}
			}(c, v)
		}
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	allBlocked := true
	for r := range results {
		if r.isPlaylist {
			if r.err != nil {
				allBlocked = false
				cancel()
			}
			continue
		}
		if r.err == nil || (!IsBlockLikeError(r.err) && !IsKnownBlockError(r.err)) {
			allBlocked = false
			cancel()
		}
	}

	return allBlocked
}

type probePlayability struct {
	PlayabilityStatus struct {
		Status          string `json:"status"`
		Reason          string `json:"reason"`
		PlayableInEmbed bool   `json:"playableInEmbed"`
	} `json:"playabilityStatus"`
}

func checkPlayability(pr probePlayability) error {
	st := pr.PlayabilityStatus
	if st.Status == "OK" {
		return nil
	}
	if st.Status == "LOGIN_REQUIRED" && strings.Contains(strings.ToLower(st.Reason), "not a bot") {
		return fmt.Errorf("%s", errBotCheckMsg)
	}
	return fmt.Errorf("cannot playback and download, status: %s, reason: %s", st.Status, st.Reason)
}

func defaultProbeVideo(ctx context.Context, hc *http.Client, visitorID string, cs clientSpec, videoID string) error {
	payload := map[string]any{
		"videoId":        videoID,
		"contentCheckOk": true,
		"racyCheckOk":    true,
		"params":         "",
		"playbackContext": map[string]any{
			"contentPlaybackContext": map[string]any{"html5Preference": "HTML5_PREF_WANTS"},
		},
		"context": map[string]any{
			"client": map[string]any{
				"hl":               "en",
				"gl":               "US",
				"timeZone":         "UTC",
				"utcOffsetMinutes": 0,
				"clientName":       cs.name,
				"clientVersion":    cs.version,
				"userAgent":        cs.userAgent,
				"deviceModel":      cs.deviceModel,
				"visitorData":      visitorID,
			},
		},
	}

	body, err := postJSON(ctx, hc, "https://www.youtube.com/youtubei/v1/player?key="+cs.key, cs, visitorID, payload)
	if err != nil {
		return err
	}

	var pr probePlayability
	if err := json.Unmarshal(body, &pr); err != nil {
		return err
	}
	if pr.PlayabilityStatus.Status != "OK" &&
		pr.PlayabilityStatus.Status != "LOGIN_REQUIRED" &&
		!pr.PlayabilityStatus.PlayableInEmbed {
		return probeWatchPage(ctx, hc, cs.userAgent, videoID)
	}
	return checkPlayability(pr)
}

func probeWatchPage(ctx context.Context, hc *http.Client, ua, videoID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.youtube.com/watch?v="+videoID+"&bpctr=9999999999&has_verified=1", nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Origin", "https://youtube.com")
	req.AddCookie(&http.Cookie{Name: "CONSENT", Value: "YES+cb.20210328-17-p0.en+FX+555", Path: "/", Domain: ".youtube.com"})

	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}
	html, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	m := watchPlayerRe.FindSubmatch(html)
	if len(m) < 2 {
		return fmt.Errorf("no ytInitialPlayerResponse found")
	}
	var pr probePlayability
	if err := json.Unmarshal(m[1], &pr); err != nil {
		return err
	}
	return checkPlayability(pr)
}

func defaultProbePlaylist(ctx context.Context, hc *http.Client, visitorID, playlistID string) error {
	payload := map[string]any{
		"browseId":       "VL" + playlistID,
		"contentCheckOk": true,
		"racyCheckOk":    true,
		"params":         "CgIQBg==",
		"context": map[string]any{
			"client": map[string]any{
				"hl":               "en",
				"gl":               "US",
				"timeZone":         "UTC",
				"utcOffsetMinutes": 0,
				"clientName":       androidProbeClient.name,
				"clientVersion":    androidProbeClient.version,
				"userAgent":        androidProbeClient.userAgent,
				"visitorData":      visitorID,
			},
		},
	}

	body, err := postJSON(ctx, hc, "https://www.youtube.com/youtubei/v1/browse?key="+androidProbeClient.key, androidProbeClient, visitorID, payload)
	if err != nil {
		return err
	}
	if !bytes.Contains(body, []byte(`"playlistVideoRenderer"`)) {
		return fmt.Errorf("playlist response missing video entries")
	}
	return nil
}

func fetchVisitorID(ctx context.Context, hc *http.Client, ua string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.youtube.com", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", ua)
	resp, err := hc.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return ""
	}
	_, rest, ok := strings.Cut(string(data), "\nytcfg.set(")
	if !ok {
		return ""
	}
	var cfg struct {
		InnertubeContext struct {
			Client struct {
				VisitorData string
			}
		} `json:"INNERTUBE_CONTEXT"`
	}
	if err := json.NewDecoder(strings.NewReader(rest)).Decode(&cfg); err != nil {
		return ""
	}
	v, _ := url.PathUnescape(cfg.InnertubeContext.Client.VisitorData)
	return v
}

func postJSON(ctx context.Context, hc *http.Client, endpoint string, cs clientSpec, visitorID string, payload any) ([]byte, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", cs.userAgent)
	req.Header.Set("Origin", "https://youtube.com")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("X-Youtube-Client-Name", "3")
	req.Header.Set("X-Youtube-Client-Version", cs.version)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	if visitorID != "" {
		req.Header.Set("x-goog-visitor-id", visitorID)
	}
	req.AddCookie(&http.Cookie{Name: "CONSENT", Value: "YES+cb.20210328-17-p0.en+FX+555", Path: "/", Domain: ".youtube.com"})

	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}
	return io.ReadAll(resp.Body)
}
