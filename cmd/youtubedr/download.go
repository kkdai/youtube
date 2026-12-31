package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kkdai/youtube/v2"
	"github.com/spf13/cobra"
)

// downloadCmd represents the download command
var downloadCmd = &cobra.Command{
	Use:   "download",
	Short: "Downloads a video or a playlist from youtube",
	Example: `youtubedr download -o "Campaign Diary.mp4" https://www.youtube.com/watch\?v\=XbNghLqsVwU
youtubedr download https://www.youtube.com/playlist\?list\=PLqAfPOrmacr963ATEroh67fbvjmTzTEx5`,
	Args: cobra.ExactArgs(1),
	Run: func(_ *cobra.Command, args []string) {
		exitOnError(downloadArg(args[0]))
	},
}

var (
	outputFile string
	outputDir  string
)

func init() {
	rootCmd.AddCommand(downloadCmd)

	downloadCmd.Flags().StringVarP(&outputFile, "filename", "o", "", "The output file, the default filename is generated from the video title.")
	downloadCmd.Flags().StringVarP(&outputDir, "directory", "d", ".", "The output directory.")
	addVideoSelectionFlags(downloadCmd.Flags())
}

func downloadArg(arg string) error {
	id, isPlaylist, err := resolveDownloadTarget(arg)
	if err != nil {
		return err
	}

	if !isPlaylist {
		if outputFile == "-" {
			log.Printf("download video %s to stdout\n", id)
		} else {
			log.Printf("download video %s to directory %s\n", id, outputDir)
		}
		return download(id, outputFile)
	}

	if outputFile == "-" {
		return errors.New("cannot output playlist to stdout (-o -)")
	}

	dl, err := getDownloader()
	if err != nil {
		return err
	}

	playlist, err := dl.GetPlaylist(id)
	if err != nil {
		return err
	}

	log.Printf("download %d videos from playlist %s to directory %s\n", len(playlist.Videos), playlist.ID, outputDir)
	return downloadPlaylistEntries(playlist.Videos, outputFile, download)
}

func downloadPlaylistEntries(entries []*youtube.PlaylistEntry, baseFile string, dl func(id, file string) error) error {
	var errs []error
	for i, v := range entries {
		file := indexedFilename(baseFile, i+1)
		if err := dl(v.ID, file); err != nil {
			errs = append(errs, fmt.Errorf("video %s: %w", v.ID, err))
		}
	}
	return errors.Join(errs...)
}

func resolveDownloadTarget(input string) (id string, isPlaylist bool, err error) {
	if playlistID, err := youtube.ExtractPlaylistID(input); err == nil {
		if playlistID == input || isPlaylistURL(input) {
			return playlistID, true, nil
		}
	} else if isPlaylistURL(input) {
		return "", false, err
	}

	videoID, err := youtube.ExtractVideoID(input)
	if err != nil {
		return "", false, err
	}
	return videoID, false, nil
}

func isPlaylistURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Query().Get("v") != "" {
		return false
	}
	path := strings.TrimSuffix(u.Path, "/")
	return path == "playlist" || strings.HasSuffix(path, "/playlist")
}

func indexedFilename(filename string, index int) string {
	if filename == "" {
		return ""
	}
	ext := filepath.Ext(filename)
	base := strings.TrimSuffix(filename, ext)
	return fmt.Sprintf("%s-%d%s", base, index, ext)
}

func shouldDownloadComposite(quality string, format *youtube.Format) bool {
	if itag, err := strconv.Atoi(quality); err == nil && itag > 0 {
		return false
	}
	if strings.HasPrefix(quality, "hd") {
		return true
	}
	return format != nil && strings.HasPrefix(format.MimeType, "video/") && format.AudioChannels == 0
}

func download(id, file string) error {
	video, format, err := getVideoWithFormat(id)
	if err != nil {
		return err
	}

	if shouldDownloadComposite(outputQuality, format) {
		if err := checkFFMPEG(); err != nil {
			return err
		}
		return downloader.DownloadComposite(context.Background(), file, video, outputQuality, mimetype, language)
	}

	return downloader.Download(context.Background(), video, format, file)
}

func checkFFMPEG() error {
	fmt.Fprintln(os.Stderr, "check ffmpeg is installed....")
	if err := exec.Command("ffmpeg", "-version").Run(); err != nil {
		return fmt.Errorf("ffmpeg is required to merge video and audio streams; install ffmpeg or use -q <itag> to download a single stream: %w", err)
	}

	return nil
}
