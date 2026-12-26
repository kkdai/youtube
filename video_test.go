package youtube

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func ExampleClient_GetStream() {
	video, err := testClient.GetVideo("https://www.youtube.com/watch?v=9_MbW9FK1fA")
	if err != nil {
		panic(err)
	}

	// Typically youtube only provides separate streams for video and audio.
	// If you want audio and video combined, take a look a the downloader package.
	formats := video.Formats.Quality("medium")
	reader, _, err := testClient.GetStream(video, &formats[0])
	if err != nil {
		panic(err)
	}

	// do something with the reader

	reader.Close()
}

func TestExtractVideoId(t *testing.T) {
	testcases := []struct {
		input      string
		expectedID string
	}{
		{
			input:      "https://www.youtube.com/watch?v=9_MbW9FK1fA",
			expectedID: "9_MbW9FK1fA",
		},
		{
			input:      "https://www.youtube.com/watch?v=-D2IEZbn5Xs&list=PLQUru4nFApg_ocT-XYXFg50_l4V2BRtwi&index=15",
			expectedID: "-D2IEZbn5Xs",
		},
	}

	for _, tc := range testcases {
		t.Run(tc.input, func(t *testing.T) {
			id, err := ExtractVideoID(tc.input)
			require.NoError(t, err)
			require.Equal(t, tc.expectedID, id)
		})
	}

}

func TestSimpleTest(t *testing.T) {
	video, err := testClient.GetVideo("https://www.youtube.com/watch?v=9_MbW9FK1fA")
	skipIfBlocked(t, err)
	require.NoError(t, err, "get body")

	// Typically youtube only provides separate streams for video and audio.
	// If you want audio and video combined, take a look a the downloader package.
	formats := video.Formats.Quality("hd1080")
	require.NotEmpty(t, formats)

	start := time.Now()
	reader, _, err := testClient.GetStream(video, &formats[0])
	skipIfBlocked(t, err)
	require.NoError(t, err, "get stream")

	t.Log("Duration Milliseconds: ", time.Since(start).Milliseconds())

	// do something with the reader
	b, err := io.ReadAll(reader)
	skipIfBlocked(t, err)
	require.NoError(t, err, "read body")

	t.Log("Downloaded ", len(b))
}

func TestDownload_Regular(t *testing.T) {
	testcases := []struct {
		name       string
		url        string
		outputFile string
		itagNo     int
		quality    string
	}{
		{
			// Video from issue #25
			name:       "default",
			url:        "https://www.youtube.com/watch?v=54e6lBE3BoQ",
			outputFile: "default_test.mp4",
			quality:    "",
		},
		{
			// Video from issue #25
			name:       "quality:medium",
			url:        "https://www.youtube.com/watch?v=54e6lBE3BoQ",
			outputFile: "medium_test.mp4",
			quality:    "medium",
		},
		{
			name: "without-filename",
			url:  "https://www.youtube.com/watch?v=n3kPvBCYT3E",
		},
		{
			name:       "Format",
			url:        "https://www.youtube.com/watch?v=54e6lBE3BoQ",
			outputFile: "hd720_test.mp4",
			itagNo:     136,
		},
		{
			name:       "AdaptiveFormat_video",
			url:        "https://www.youtube.com/watch?v=54e6lBE3BoQ",
			outputFile: "adaptiveStream_video_test.m4v",
			itagNo:     134,
		},
		{
			name:       "AdaptiveFormat_audio",
			url:        "https://www.youtube.com/watch?v=54e6lBE3BoQ",
			outputFile: "adaptiveStream_audio_test.m4a",
			itagNo:     140,
		},
		{
			// Video from issue #138
			name:       "NotPlayableInEmbed",
			url:        "https://www.youtube.com/watch?v=gr-IqFcNExY",
			outputFile: "not_playable_in_embed.mp4",
		},
	}
	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			require := require.New(t)

			video, err := testClient.GetVideo(tc.url)
			skipIfBlocked(t, err)
			require.NoError(err)

			formats := video.Formats
			if tc.itagNo > 0 {
				formats = formats.Itag(tc.itagNo)
				require.NotEmpty(formats)
			}

			url, err := testClient.GetStreamURL(video, &formats[0])
			skipIfBlocked(t, err)
			require.NoError(err)
			require.NotEmpty(url)
		})
	}
}

func TestDownload_WhenPlayabilityStatusIsNotOK(t *testing.T) {
	testcases := []struct {
		issue   string
		videoID string
		err     string
	}{
		{
			issue:   "issue#65",
			videoID: "9ja-K2FslBU",
			err:     `status: ERROR`,
		},
		{
			issue:   "issue#59",
			videoID: "yZIXLfi8CZQ",
			err:     ErrVideoPrivate.Error(),
		},
	}

	for _, tc := range testcases {
		t.Run(tc.issue, func(t *testing.T) {
			_, err := testClient.GetVideo(tc.videoID)
			skipIfBlocked(t, err)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.err)
		})
	}
}

// See https://github.com/kkdai/youtube/pull/238
func TestDownload_SensitiveContent(t *testing.T) {
	// The embedded client can't confirm the age without a login
	client := Client{client: &EmbeddedClient}

	// Age-gated video with embedding disabled, taken from yt-dlp's test cases
	_, err := client.GetVideo("Tq92D6wQ1mg")
	skipIfBlocked(t, err)
	require.ErrorIs(t, err, ErrLoginRequired)
	require.EqualError(t, err, "login required to confirm your age")
}

func TestDownload_AgeRestrictionKeepsClient(t *testing.T) {
	client := Client{}

	// Falls back to the embedded client internally
	_, err := client.GetVideo("Tq92D6wQ1mg")
	skipIfBlocked(t, err)
	require.EqualError(t, err, "can't bypass age restriction: embedding of this video has been disabled")
	require.Same(t, &DefaultClient, client.client)
}

func TestParse_PublishDate(t *testing.T) {
	testcases := []struct {
		videoID     string
		publishDate time.Time
	}{
		{"eRqCe_VHs6M", time.Date(2020, time.July, 11, 13, 29, 21, 0, time.UTC)},
	}

	for _, tc := range testcases {
		t.Run(tc.videoID, func(t *testing.T) {
			got, err := testClient.GetVideo(tc.videoID)
			skipIfBlocked(t, err)
			if err != nil {
				t.Fatalf("video parsing failed")
			}
			require.Equal(t, tc.publishDate, got.PublishDate)
		})
	}
}

func TestIsVideoDownloadable_LoginRequired(t *testing.T) {
	tests := []struct {
		reason string
		err    error
	}{
		{"This video may be inappropriate for some users.", ErrLoginRequired},
		{"Sign in to confirm your age", ErrLoginRequired},
		{"This video is private", ErrVideoPrivate},
		{"Sign in to confirm you’re not a bot", ErrBotCheck},
		{"Sign in to confirm you're not a bot", ErrBotCheck},
	}

	for _, tc := range tests {
		t.Run(tc.reason, func(t *testing.T) {
			var prData playerResponseData
			prData.PlayabilityStatus.Status = "LOGIN_REQUIRED"
			prData.PlayabilityStatus.Reason = tc.reason

			err := (&Video{}).isVideoDownloadable(prData, false)
			require.ErrorIs(t, err, tc.err)
		})
	}
}

func TestVideoFromID_Thumbnails(t *testing.T) {
	makeResponse := func(thumbs Thumbnails) string {
		var pr playerResponseData
		pr.PlayabilityStatus.Status = "OK"
		pr.VideoDetails.Thumbnail.Thumbnails = thumbs
		pr.StreamingData.AdaptiveFormats = []Format{
			{ItagNo: 140, MimeType: "audio/mp4", URL: "https://example.com/audio"},
		}
		b, err := json.Marshal(pr)
		require.NoError(t, err)
		return string(b)
	}

	baseThumbs := Thumbnails{
		{URL: "https://i.ytimg.com/vi/abc/default.jpg", Width: 120, Height: 90},
		{URL: "https://i.ytimg.com/vi/abc/sddefault.jpg", Width: 640, Height: 480},
	}

	tests := []struct {
		name           string
		innertube      Thumbnails
		html           Thumbnails
		expectedThumbs Thumbnails
	}{
		{
			name:      "html has larger thumbnail sorted ascending",
			innertube: baseThumbs,
			html: Thumbnails{
				{URL: "https://i.ytimg.com/vi/abc/maxresdefault.jpg", Width: 1920, Height: 1080},
				{URL: "https://i.ytimg.com/vi/abc/hqdefault.jpg", Width: 168, Height: 94},
				{URL: "https://i.ytimg.com/vi/abc/hq336.jpg", Width: 336, Height: 188},
			},
			expectedThumbs: Thumbnails{
				{URL: "https://i.ytimg.com/vi/abc/hqdefault.jpg", Width: 168, Height: 94},
				{URL: "https://i.ytimg.com/vi/abc/hq336.jpg", Width: 336, Height: 188},
				{URL: "https://i.ytimg.com/vi/abc/maxresdefault.jpg", Width: 1920, Height: 1080},
			},
		},
		{
			name:           "html has no thumbnails keeps original",
			innertube:      baseThumbs,
			html:           nil,
			expectedThumbs: baseThumbs,
		},
		{
			name:      "html has smaller or equal thumbnails keeps original",
			innertube: baseThumbs,
			html: Thumbnails{
				{URL: "https://i.ytimg.com/vi/abc/small.jpg", Width: 320, Height: 180},
				{URL: "https://i.ytimg.com/vi/abc/same.jpg", Width: 640, Height: 480},
			},
			expectedThumbs: baseThumbs,
		},
		{
			name:      "innertube has no thumbnails uses html sorted ascending",
			innertube: nil,
			html: Thumbnails{
				{URL: "https://i.ytimg.com/vi/abc/sd.jpg", Width: 640, Height: 480},
				{URL: "https://i.ytimg.com/vi/abc/default.jpg", Width: 120, Height: 90},
			},
			expectedThumbs: Thumbnails{
				{URL: "https://i.ytimg.com/vi/abc/default.jpg", Width: 120, Height: 90},
				{URL: "https://i.ytimg.com/vi/abc/sd.jpg", Width: 640, Height: 480},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			innertubeBody := makeResponse(tc.innertube)
			htmlBody := "<html><script>var ytInitialPlayerResponse = " + makeResponse(tc.html) + ";</script></html>"

			client := Client{
				HTTPClient: playerParamsHTTPClient(t, func(req *http.Request) string {
					switch req.URL.Path {
					case "/youtubei/v1/player":
						return innertubeBody
					case "/watch":
						return htmlBody
					default:
						t.Fatalf("unexpected request path %q", req.URL.Path)
						return ""
					}
				}),
			}

			video, err := client.GetVideo("9_MbW9FK1fA")
			require.NoError(t, err)
			require.Equal(t, tc.expectedThumbs, video.Thumbnails)
		})
	}
}
