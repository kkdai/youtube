package main

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

type failingWriter struct {
	err error
}

func (f failingWriter) Write(_ []byte) (int, error) {
	return 0, f.err
}

func TestWritePlaylistVideoIDsOutput(t *testing.T) {
	info := &PlaylistInfo{
		Title:  "Test Playlist",
		Author: "Tester",
		Videos: []VideoInfo{
			{ID: "rFejpH_tAHM"},
			{ID: "-9BsEvS2uHU"},
			{ID: "XbNghLqsVwU"},
		},
	}

	var buf bytes.Buffer
	err := writePlaylistVideoIDsOutput(&buf, info)
	require.NoError(t, err)
	require.Equal(t, "rFejpH_tAHM\n-9BsEvS2uHU\nXbNghLqsVwU\n", buf.String())
}

func TestWritePlaylistVideoIDsOutput_Empty(t *testing.T) {
	var buf bytes.Buffer
	err := writePlaylistVideoIDsOutput(&buf, &PlaylistInfo{})
	require.NoError(t, err)
	require.Empty(t, buf.String())
}

func TestWritePlaylistVideoIDsOutput_WriterError(t *testing.T) {
	writeErr := errors.New("write failed")
	err := writePlaylistVideoIDsOutput(failingWriter{err: writeErr}, &PlaylistInfo{
		Videos: []VideoInfo{{ID: "rFejpH_tAHM"}},
	})
	require.ErrorIs(t, err, writeErr)
}

func TestWriteOutput_VideoIDs(t *testing.T) {
	prev := outputFormat
	t.Cleanup(func() { outputFormat = prev })

	info := &PlaylistInfo{
		Videos: []VideoInfo{
			{ID: "rFejpH_tAHM"},
			{ID: "-9BsEvS2uHU"},
		},
	}

	outputFormat = outputFormatVideoIDs
	var buf bytes.Buffer
	err := writeOutput(&buf, info, map[string]outputWriter{
		outputFormatVideoIDs: func(w io.Writer) error {
			return writePlaylistVideoIDsOutput(w, info)
		},
	})
	require.NoError(t, err)
	require.Equal(t, "rFejpH_tAHM\n-9BsEvS2uHU\n", buf.String())
}

func TestFormatFlagHelpAndValidation(t *testing.T) {
	prev := outputFormat
	t.Cleanup(func() { outputFormat = prev })

	infoFlag := infoCmd.Flags().Lookup("format")
	require.NotNil(t, infoFlag)
	require.NotContains(t, infoFlag.Usage, outputFormatVideoIDs)

	listFlag := listCmd.Flags().Lookup("format")
	require.NotNil(t, listFlag)
	require.Contains(t, listFlag.Usage, outputFormatVideoIDs)

	outputFormat = outputFormatVideoIDs
	require.Error(t, infoCmd.PreRunE(infoCmd, nil))
	require.NoError(t, listCmd.PreRunE(listCmd, nil))

	outputFormat = "unknown"
	require.Error(t, infoCmd.PreRunE(infoCmd, nil))
	require.Error(t, listCmd.PreRunE(listCmd, nil))
}

func TestDownloadCommand_DashPrefixedIDAfterDoubleDash(t *testing.T) {
	err := downloadCmd.ParseFlags([]string{"--", "-9BsEvS2uHU"})
	require.NoError(t, err)
	require.Equal(t, []string{"-9BsEvS2uHU"}, downloadCmd.Flags().Args())
}
