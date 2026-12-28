//go:build integration && !race

// Excluded under -race because goja player solving is >15x slower with the race detector; concurrency is race-tested offline.

package youtube

import (
	"context"
	"crypto/sha256"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTVClientDownloadCipheredStream(t *testing.T) {
	const (
		videoID        = "T9lV5-wbPqw"
		targetItag     = 140
		expectedSize   = int64(4417292)
		expectedTitle  = "A Meaningful Moment Through a Meaning (less) Process"
		expectedAuthor = "Stars of the Lid - Topic"
	)

	downloadItagHash := func(t *testing.T, info ClientInfo, requireCipher bool) ([sha256.Size]byte, *Video) {
		t.Helper()
		origDefault := DefaultClient
		DefaultClient = info
		defer func() { DefaultClient = origDefault }()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()

		var client Client
		video, err := client.GetVideoContext(ctx, videoID)
		skipIfBlocked(t, err)
		require.NoError(t, err)
		require.NotNil(t, video)

		formats := video.Formats.Itag(targetItag)
		require.NotEmpty(t, formats, "expected itag %d in %s formats", targetItag, info.Name)
		if requireCipher {
			require.NotEmpty(t, formats[0].Cipher, "expected %s format to carry signatureCipher", info.Name)
		}

		reader, size, err := client.GetStreamContext(ctx, video, &formats[0])
		skipIfBlocked(t, err)
		require.NoError(t, err)
		defer reader.Close()
		require.Equal(t, expectedSize, size)

		h := sha256.New()
		n, err := io.Copy(h, reader)
		skipIfBlocked(t, err)
		require.NoError(t, err)
		require.Equal(t, expectedSize, n)

		var sum [sha256.Size]byte
		copy(sum[:], h.Sum(nil))
		return sum, video
	}

	tvSum, tvVideo := downloadItagHash(t, TVClient, true)
	require.Equal(t, expectedTitle, tvVideo.Title)
	require.Equal(t, expectedAuthor, tvVideo.Author)

	visionSum, _ := downloadItagHash(t, VisionOSClient, false)
	require.Equal(t, visionSum, tvSum, "TVClient and VisionOSClient itag %d bytes must match", targetItag)
}
