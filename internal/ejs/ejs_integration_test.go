//go:build integration && !race

// Excluded under -race because goja player solving is >15x slower with the race detector; concurrency is race-tested offline.

package ejs_test

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kkdai/youtube/v2/internal/ciblock"
	"github.com/kkdai/youtube/v2/internal/ejs"
	"github.com/stretchr/testify/require"
)

// TestKnownAnswerVectors verifies ejs solving against independent known-answer
// test vectors from upstream yt-dlp/ejs 0.9.0 (src/yt/solver/test/tests.ts).
func TestKnownAnswerVectors(t *testing.T) {
	const (
		nInput   = "rYKKd90cGmViBQaX"
		sigInput = "000102030405060708090A0B0C0D0E0F101112131415161718191A1B1C1D1E1F202122232425262728292A2B2C2D2E2F303132333435363738393A3B3C3D3E3F404142434445464748494A4B4C4D4E4F505152535455565758595A5B5C5D5E5F606162636465666768696A"
	)

	vectors := []struct {
		playerID string
		wantN    string
		wantSig  string
	}{
		{
			playerID: "a8a2a618",
			wantN:    "xDNSyvZQDCkp",
			wantSig:  "67666564636261605F5E5D5C5B5A595857565554535251504F4E4D4C4B4A494847464544434241403F3E3D3C3B3A393837363534333231302F2E2D2C2B2A292827262524232221201F1E1D1C1B1A191817161514131211100F000D0C0B0A0908070605040302010E",
		},
		{
			playerID: "6509f6ab",
			wantN:    "YpzULeVdWNBp",
			wantSig:  "2002030405063D08090A0B0C0D0E0F101112131415161718191A1B1C011E1F1D2122232425262728292A2B2C2D2E2F303132333435363738393A3B3C003E3F404142434445464748494A4B4C4D4E4F505152535455565758595A5B5C5D5E5F606162636465666768696A",
		},
	}

	sigInputBytes, err := hex.DecodeString(sigInput)
	require.NoError(t, err)
	sigInputRaw := string(sigInputBytes)

	hc := &http.Client{Timeout: 30 * time.Second}

	for _, tc := range vectors {
		t.Run(tc.playerID, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()

			playerURL := fmt.Sprintf("https://www.youtube.com/s/player/%s/player_ias.vflset/en_US/base.js", tc.playerID)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, playerURL, nil)
			require.NoError(t, err)
			resp, err := hc.Do(req)
			if err != nil {
				ciblock.SkipIfBlocked(t, err)
				require.NoError(t, err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				statusErr := fmt.Errorf("unexpected status code: %d", resp.StatusCode)
				ciblock.SkipIfBlocked(t, statusErr)
				require.Equal(t, http.StatusOK, resp.StatusCode)
			}
			playerJS, err := io.ReadAll(resp.Body)
			require.NoError(t, err)

			t0 := time.Now()
			player, err := ejs.Preprocess(ctx, playerJS)
			require.NoError(t, err)
			nOut, sigOut, err := player.Solve(ctx, nInput, sigInputRaw)
			require.NoError(t, err)
			firstDur := time.Since(t0)

			require.Equal(t, tc.wantN, nOut)
			require.Equal(t, tc.wantSig, strings.ToUpper(hex.EncodeToString([]byte(sigOut))))

			// Cached preprocess + solve
			t1 := time.Now()
			cachedPlayer, err := ejs.Preprocess(ctx, playerJS)
			require.NoError(t, err)
			nOut2, sigOut2, err := cachedPlayer.Solve(ctx, nInput, sigInputRaw)
			require.NoError(t, err)
			cachedDur := time.Since(t1)

			require.Equal(t, tc.wantN, nOut2)
			require.Equal(t, tc.wantSig, strings.ToUpper(hex.EncodeToString([]byte(sigOut2))))
			t.Logf("player=%s first=%s cached=%s", tc.playerID, firstDur, cachedDur)
		})
	}
}
