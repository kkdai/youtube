//go:build integration && !race

// Excluded under -race because goja player solving is >15x slower with the race detector; concurrency is race-tested offline.

package youtube

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSignedIn(t *testing.T) {
	cookiesFile := os.Getenv("YOUTUBE_COOKIES_FILE")
	if cookiesFile == "" {
		t.Skip("YOUTUBE_COOKIES_FILE not set")
	}

	videoID := os.Getenv("YOUTUBE_TEST_VIDEO")
	if videoID == "" {
		videoID = "T9lV5-wbPqw"
	}

	var client Client
	require.NoError(t, client.SetCookiesFromFile(cookiesFile))

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	video, err := client.GetVideoContext(ctx, videoID)
	skipIfBlocked(t, err)
	require.NoError(t, err)
	require.NotNil(t, video)

	audioFormats := video.Formats.Type("audio")
	require.NotEmpty(t, audioFormats, "expected at least one audio format")
	audioFormats.Sort()
	for _, f := range audioFormats {
		br := f.AverageBitrate
		if br == 0 {
			br = f.Bitrate
		}
		t.Logf("audio_format itag=%d mime=%q bitrate=%d", f.ItagNo, f.MimeType, br)
	}
	best := audioFormats[0]

	reader, size, err := client.GetStreamContext(ctx, video, &best)
	skipIfBlocked(t, err)
	require.NoError(t, err)
	defer reader.Close()

	n, err := io.Copy(io.Discard, reader)
	skipIfBlocked(t, err)
	require.NoError(t, err)
	require.Greater(t, n, int64(0))
	if size > 0 {
		require.Equal(t, size, n)
	}

	bitrate := best.AverageBitrate
	if bitrate == 0 {
		bitrate = best.Bitrate
	}
	t.Logf("playability=OK itag=%d mime=%q bitrate=%d contentLength=%d downloaded=%d",
		best.ItagNo, best.MimeType, bitrate, size, n)
}
