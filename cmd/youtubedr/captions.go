package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/olekukonko/tablewriter/tw"
	"github.com/spf13/cobra"

	"github.com/kkdai/youtube/v2"
	ytdl "github.com/kkdai/youtube/v2/downloader"
)

const (
	captionFormatSRT = "srt"
	captionFormatVTT = "vtt"
	captionFormatTXT = "txt"
)

var captionFormats = []string{captionFormatSRT, captionFormatVTT, captionFormatTXT}

var (
	captionLang       string
	captionList       bool
	captionFormat     string
	captionOutputFile string
	captionOutputDir  string
)

var captionsCmd = &cobra.Command{
	Use:   "captions",
	Short: "Download or list captions for a video",
	Args:  cobra.ExactArgs(1),
	PreRunE: func(_ *cobra.Command, _ []string) error {
		if captionList {
			return nil
		}
		return checkCaptionFormat(captionFormat)
	},
	Run: func(_ *cobra.Command, args []string) {
		exitOnError(runCaptions(args[0]))
	},
}

func init() {
	rootCmd.AddCommand(captionsCmd)

	captionsCmd.Flags().StringVarP(&captionLang, "language", "l", "en", "Caption language code")
	captionsCmd.Flags().BoolVar(&captionList, "list", false, "List available caption languages")
	captionsCmd.Flags().StringVarP(&captionFormat, "format", "f", captionFormatSRT, "Caption format ("+strings.Join(captionFormats, "/")+")")
	captionsCmd.Flags().StringVarP(&captionOutputFile, "filename", "o", "", "The output file, defaults to <title>.<language>.<format>")
	captionsCmd.Flags().StringVarP(&captionOutputDir, "directory", "d", ".", "The output directory")
}

func checkCaptionFormat(format string) error {
	if slices.Contains(captionFormats, format) {
		return nil
	}
	return fmt.Errorf("invalid caption format %q (supported: %s)", format, strings.Join(captionFormats, ", "))
}

func runCaptions(videoArg string) error {
	dl, err := getDownloader()
	if err != nil {
		return err
	}
	video, err := dl.GetVideo(videoArg)
	if err != nil {
		return err
	}

	if captionList {
		return writeCaptionTrackList(os.Stdout, video.CaptionTracks)
	}

	if err := ensureCaptionLanguage(video.CaptionTracks, captionLang); err != nil {
		return err
	}

	transcript, err := dl.GetTranscript(video, captionLang)
	if err != nil {
		return err
	}

	destPath := captionOutputPath(video.Title, captionLang, captionFormat, captionOutputFile, captionOutputDir)
	if dir := filepath.Dir(destPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}

	f, err := os.Create(destPath)
	if err != nil {
		return err
	}

	writeErr := writeCaptions(f, transcript, captionFormat)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}

	fmt.Println("Saved captions to", destPath)
	return nil
}

func ensureCaptionLanguage(tracks []youtube.CaptionTrack, lang string) error {
	if len(tracks) == 0 {
		return fmt.Errorf("no captions available for this video")
	}

	available := make([]string, 0, len(tracks))
	for _, t := range tracks {
		if t.LanguageCode == lang {
			return nil
		}
		if t.LanguageCode != "" && !slices.Contains(available, t.LanguageCode) {
			available = append(available, t.LanguageCode)
		}
	}

	return fmt.Errorf("captions not found for language %q (available: %s)", lang, strings.Join(available, ", "))
}

func writeCaptionTrackList(w io.Writer, tracks []youtube.CaptionTrack) error {
	if len(tracks) == 0 {
		_, err := fmt.Fprintln(w, "No captions available.")
		return err
	}

	table := newTable(w, tw.AlignLeft, tw.AlignLeft, tw.AlignLeft)
	table.Header("LANGUAGE", "NAME", "AUTO")

	for _, t := range tracks {
		auto := "no"
		if t.Kind == "asr" {
			auto = "yes"
		}
		if err := table.Append([]string{t.LanguageCode, t.Name.SimpleText, auto}); err != nil {
			return err
		}
	}

	return table.Render()
}

func captionOutputPath(title, lang, format, outputFile, outputDir string) string {
	if outputFile == "" {
		outputFile = fmt.Sprintf("%s.%s.%s", ytdl.SanitizeFilename(title), lang, format)
	}
	if outputDir != "" {
		return filepath.Join(outputDir, outputFile)
	}
	return outputFile
}

func writeCaptions(w io.Writer, transcript youtube.VideoTranscript, format string) error {
	switch format {
	case captionFormatSRT:
		return writeSRT(w, transcript)
	case captionFormatVTT:
		return writeVTT(w, transcript)
	case captionFormatTXT:
		return writeTXT(w, transcript)
	default:
		return checkCaptionFormat(format)
	}
}

func writeSRT(w io.Writer, transcript youtube.VideoTranscript) error {
	cueIndex := 0
	for i := range transcript {
		text := cleanCueText(transcript[i].Text)
		if text == "" {
			continue
		}
		cueIndex++
		start := formatCaptionTimestamp(transcript[i].StartMs, ',')
		end := formatCaptionTimestamp(segmentEndMs(transcript, i), ',')
		if _, err := fmt.Fprintf(w, "%d\n%s --> %s\n%s\n\n", cueIndex, start, end, text); err != nil {
			return err
		}
	}
	return nil
}

func writeVTT(w io.Writer, transcript youtube.VideoTranscript) error {
	if _, err := io.WriteString(w, "WEBVTT\n\n"); err != nil {
		return err
	}
	for i := range transcript {
		text := cleanCueText(transcript[i].Text)
		if text == "" {
			continue
		}
		start := formatCaptionTimestamp(transcript[i].StartMs, '.')
		end := formatCaptionTimestamp(segmentEndMs(transcript, i), '.')
		if _, err := fmt.Fprintf(w, "%s --> %s\n%s\n\n", start, end, text); err != nil {
			return err
		}
	}
	return nil
}

func writeTXT(w io.Writer, transcript youtube.VideoTranscript) error {
	for i := range transcript {
		text := cleanCueText(transcript[i].Text)
		if text == "" {
			continue
		}
		if _, err := fmt.Fprintln(w, text); err != nil {
			return err
		}
	}
	return nil
}

func segmentEndMs(transcript youtube.VideoTranscript, i int) int {
	start := transcript[i].StartMs
	end := start + transcript[i].Duration
	if i+1 < len(transcript) {
		nextStart := transcript[i+1].StartMs
		if nextStart > start && (end > nextStart || end <= start) {
			end = nextStart
		}
	}
	if end < start {
		end = start
	}
	return end
}

func cleanCueText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	rawLines := strings.Split(s, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return strings.Join(lines, "\n")
}

func formatCaptionTimestamp(ms int, sep byte) string {
	if ms < 0 {
		ms = 0
	}
	hours := ms / 3600000
	minutes := (ms % 3600000) / 60000
	seconds := (ms % 60000) / 1000
	millis := ms % 1000
	return fmt.Sprintf("%02d:%02d:%02d%c%03d", hours, minutes, seconds, sep, millis)
}
