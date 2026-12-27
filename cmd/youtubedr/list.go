package main

import (
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"
)

type PlaylistInfo struct {
	Title  string
	Author string
	Videos []VideoInfo
}

var (
	// listCmd represents the list command
	listCmd = &cobra.Command{
		Use:   "list",
		Short: "Print metadata of the desired playlist",
		Args:  cobra.ExactArgs(1),
		PreRunE: func(_ *cobra.Command, _ []string) error {
			return checkOutputFormat(outputFormatVideoIDs)
		},
		Run: func(_ *cobra.Command, args []string) {
			dl, err := getDownloader()
			exitOnError(err)
			playlist, err := dl.GetPlaylist(args[0])
			exitOnError(err)

			playlistInfo := PlaylistInfo{
				Title:  playlist.Title,
				Author: playlist.Author,
			}
			for _, v := range playlist.Videos {
				playlistInfo.Videos = append(playlistInfo.Videos, VideoInfo{
					ID:       v.ID,
					Title:    v.Title,
					Author:   v.Author,
					Duration: v.Duration.String(),
				})
			}

			exitOnError(writeOutput(os.Stdout, &playlistInfo, map[string]outputWriter{
				outputFormatPlain: func(w io.Writer) error {
					return writePlaylistOutput(w, &playlistInfo)
				},
				outputFormatVideoIDs: func(w io.Writer) error {
					return writePlaylistVideoIDsOutput(w, &playlistInfo)
				},
			}))
		},
	}
)

func writePlaylistVideoIDsOutput(w io.Writer, info *PlaylistInfo) error {
	for _, v := range info.Videos {
		if _, err := fmt.Fprintln(w, v.ID); err != nil {
			return err
		}
	}
	return nil
}

func writePlaylistOutput(w io.Writer, info *PlaylistInfo) error {
	fmt.Println("Title:      ", info.Title)
	fmt.Println("Author:     ", info.Author)
	fmt.Println("# Videos:   ", len(info.Videos))
	fmt.Println()

	table := newTable(w)
	table.Header("ID", "AUTHOR", "TITLE", "DURATION")

	for _, vid := range info.Videos {
		err := table.Append([]string{
			vid.ID,
			vid.Author,
			vid.Title,
			fmt.Sprintf("%v", vid.Duration),
		})
		if err != nil {
			return err
		}
	}

	return table.Render()
}

func init() {
	rootCmd.AddCommand(listCmd)
	addFormatFlag(listCmd.Flags(), outputFormatVideoIDs)
}
