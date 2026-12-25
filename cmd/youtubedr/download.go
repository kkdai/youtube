package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os/exec"
	"path/filepath"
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
	ffmpegCheck error
	outputFile  string
	outputDir   string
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
		log.Printf("download video %s to directory %s\n", id, outputDir)
		return download(id, outputFile)
	}

	playlist, err := getDownloader().GetPlaylist(id)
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

func download(id, file string) error {
	video, format, err := getVideoWithFormat(id)
	if err != nil {
		return err
	}

	if strings.HasPrefix(outputQuality, "hd") {
		if err := checkFFMPEG(); err != nil {
			return err
		}
		return downloader.DownloadComposite(context.Background(), file, video, outputQuality, mimetype, language)
	}

	return downloader.Download(context.Background(), video, format, file)
}

func checkFFMPEG() error {
	fmt.Println("check ffmpeg is installed....")
	if err := exec.Command("ffmpeg", "-version").Run(); err != nil {
		ffmpegCheck = fmt.Errorf("please check ffmpegCheck is installed correctly")
	}

	return ffmpegCheck
}
