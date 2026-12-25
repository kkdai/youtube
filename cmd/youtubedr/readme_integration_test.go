//go:build integration

package main

import (
	"errors"
	"net/http"
	"strconv"
	"testing"

	"github.com/kkdai/youtube/v2"
	"github.com/stretchr/testify/require"
)

func TestREADMEItagsExist(t *testing.T) {
	type itagCase struct {
		lineNum int
		rawLine string
		itag    int
		target  string
	}

	var cases []itagCase
	for _, rc := range extractREADMECommands(t) {
		cmd, cmdArgs, err := rootCmd.Find(rc.args)
		require.NoErrorf(t, err, "README.md:%d: %q", rc.lineNum, rc.rawLine)
		if cmd != downloadCmd && cmd != urlCmd {
			continue
		}

		cmd.InheritedFlags()
		snaps := snapshotFlags(rootCmd.PersistentFlags(), cmd.Flags())
		err = cmd.ParseFlags(cmdArgs)
		quality := outputQuality
		posArgs := append([]string(nil), cmd.Flags().Args()...)
		restoreFlags(t, snaps)
		require.NoErrorf(t, err, "README.md:%d: %q", rc.lineNum, rc.rawLine)

		itag, convErr := strconv.Atoi(quality)
		if convErr != nil || itag <= 0 || len(posArgs) == 0 {
			continue
		}

		cases = append(cases, itagCase{
			lineNum: rc.lineNum,
			rawLine: rc.rawLine,
			itag:    itag,
			target:  posArgs[0],
		})
	}

	require.NotEmpty(t, cases, "expected at least one numeric -q <itag> command in README.md")

	client := youtube.Client{}
	cache := make(map[string]*youtube.Video)

	for _, tc := range cases {
		video, ok := cache[tc.target]
		if !ok {
			var err error
			video, err = client.GetVideo(tc.target)
			if errors.Is(err, youtube.ErrBotCheck) ||
				errors.Is(err, youtube.ErrRateLimited) ||
				errors.Is(err, youtube.ErrUnexpectedStatusCode(http.StatusTooManyRequests)) {
				t.Skipf("skipping README.md:%d due to YouTube rate limit or bot check: %v", tc.lineNum, err)
			}
			require.NoErrorf(t, err, "README.md:%d: GetVideo(%q) failed for %q", tc.lineNum, tc.target, tc.rawLine)
			cache[tc.target] = video
		}

		found := video.Formats.Itag(tc.itag)
		require.NotEmptyf(t, found, "README.md:%d: itag %d not found in video %s for %q", tc.lineNum, tc.itag, video.ID, tc.rawLine)
	}
}
