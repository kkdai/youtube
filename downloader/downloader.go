package downloader

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kkdai/youtube/v2"
	"github.com/vbauerster/mpb/v8"
	"github.com/vbauerster/mpb/v8/decor"
)

// Downloader offers high level functions to download videos into files
type Downloader struct {
	youtube.Client
	OutputDir string // optional directory to store the files
}

func (dl *Downloader) getOutputFile(v *youtube.Video, format *youtube.Format, outputFile string) (string, error) {
	if outputFile == "" {
		outputFile = SanitizeFilename(v.Title)
		outputFile += pickIdealFileExtension(format.MimeType)
	}

	if dl.OutputDir != "" {
		if err := os.MkdirAll(dl.OutputDir, 0o755); err != nil {
			return "", err
		}
		outputFile = filepath.Join(dl.OutputDir, outputFile)
	}

	return outputFile, nil
}

// Download : Starting download video by arguments.
func (dl *Downloader) Download(ctx context.Context, v *youtube.Video, format *youtube.Format, outputFile string) error {
	youtube.Logger.Info(
		"Downloading video",
		"id", v.ID,
		"quality", format.Quality,
		"mimeType", format.MimeType,
	)
	if outputFile == "-" {
		return dl.videoDLWorker(ctx, os.Stdout, v, format)
	}

	destFile, err := dl.getOutputFile(v, format, outputFile)
	if err != nil {
		return err
	}

	// Create output file
	out, err := os.Create(destFile)
	if err != nil {
		return err
	}
	defer out.Close()

	return dl.videoDLWorker(ctx, out, v, format)
}

// DownloadComposite : Downloads audio and video streams separately and merges them via ffmpeg.
func (dl *Downloader) DownloadComposite(ctx context.Context, outputFile string, v *youtube.Video, quality string, mimetype, language string) error {
	videoFormat, audioFormat, err1 := getVideoAudioFormats(v, quality, mimetype, language)
	if err1 != nil {
		return err1
	}

	log := youtube.Logger.With("id", v.ID)

	log.Info(
		"Downloading composite video",
		"videoQuality", videoFormat.QualityLabel,
		"videoMimeType", videoFormat.MimeType,
		"audioMimeType", audioFormat.MimeType,
	)

	destFile := outputFile
	var outputDir string
	if outputFile == "-" {
		outputDir = os.TempDir()
	} else {
		var err error
		destFile, err = dl.getOutputFile(v, videoFormat, outputFile)
		if err != nil {
			return err
		}
		outputDir = filepath.Dir(destFile)
	}

	// Create temporary video file
	videoFile, err := os.CreateTemp(outputDir, "youtube_*.m4v")
	if err != nil {
		return err
	}
	defer closeAndRemoveFile(videoFile, log)

	// Create temporary audio file
	audioFile, err := os.CreateTemp(outputDir, "youtube_*.m4a")
	if err != nil {
		return err
	}
	defer closeAndRemoveFile(audioFile, log)

	log.Debug("Downloading video file...")
	err = dl.videoDLWorker(ctx, videoFile, v, videoFormat)
	if err != nil {
		return err
	}

	log.Debug("Downloading audio file...")
	err = dl.videoDLWorker(ctx, audioFile, v, audioFormat)
	if err != nil {
		return err
	}

	args := []string{
		"-y",
		"-i", videoFile.Name(),
		"-i", audioFile.Name(),
		"-c", "copy", // Just copy without re-encoding
		"-shortest", // Finish encoding when the shortest input stream ends
		"-loglevel", "warning",
	}
	args = append(args, ffmpegOutputArgs(videoFormat.MimeType, destFile)...)

	//nolint:gosec
	ffmpegVersionCmd := exec.CommandContext(ctx, "ffmpeg", args...)
	ffmpegVersionCmd.Stderr = os.Stderr
	ffmpegVersionCmd.Stdout = os.Stdout
	log.Info("merging video and audio", "output", destFile)

	return ffmpegVersionCmd.Run()
}

func ffmpegOutputArgs(videoMimeType, destFile string) []string {
	if destFile != "-" {
		return []string{destFile}
	}
	mediaType, _, _ := mime.ParseMediaType(videoMimeType)
	switch mediaType {
	case "video/webm":
		return []string{"-f", "webm", "pipe:1"}
	case "video/x-matroska":
		return []string{"-f", "matroska", "pipe:1"}
	default:
		return []string{"-movflags", "frag_keyframe+empty_moov", "-f", "mp4", "pipe:1"}
	}
}

func closeAndRemoveFile(file *os.File, log *slog.Logger) {
	if err := file.Close(); err != nil {
		log.Error("Failed to close file", "error", err)
		return
	}
	err := os.Remove(file.Name())
	if err != nil {
		log.Error("Failed to delete file", "error", err)
	}
}

func getVideoAudioFormats(v *youtube.Video, quality string, mimetype, language string) (*youtube.Format, *youtube.Format, error) {
	videoFormats := v.Formats.Type("video").AudioChannels(0)
	if mimetype != "" {
		videoFormats = videoFormats.Type(mimetype)
	}
	if quality != "" {
		videoFormats = videoFormats.Quality(quality)
	}
	if len(videoFormats) == 0 {
		return nil, nil, errors.New("no video format found after filtering")
	}
	videoFormats.Sort()
	videoFormat := &videoFormats[0]

	allAudio := v.Formats.Type("audio")
	if language != "" {
		allAudio = allAudio.Language(language)
	}
	if len(allAudio) == 0 {
		return nil, nil, errors.New("no audio format found after filtering")
	}

	var audioFormats youtube.FormatList
	if mimetype != "" {
		audioFormats = allAudio.Type(mimetype)
	}
	if len(audioFormats) == 0 {
		if audioContainer := matchingAudioMimeType(videoFormat.MimeType); audioContainer != "" {
			audioFormats = allAudio.Type(audioContainer)
		}
	}
	if len(audioFormats) == 0 {
		audioFormats = allAudio
	}

	audioFormats.Sort()
	return videoFormat, &audioFormats[0], nil
}

func matchingAudioMimeType(videoMimeType string) string {
	mediaType, _, err := mime.ParseMediaType(videoMimeType)
	if err != nil {
		return ""
	}
	if sub, ok := strings.CutPrefix(mediaType, "video/"); ok {
		return "audio/" + sub
	}
	return ""
}

func (dl *Downloader) videoDLWorker(ctx context.Context, out io.Writer, video *youtube.Video, format *youtube.Format) error {
	stream, size, err := dl.GetStreamContext(ctx, video, format)
	if err != nil {
		return err
	}

	prog := &progress{
		contentLength: float64(size),
	}

	// create progress bar
	progress := mpb.New(mpb.WithWidth(64), mpb.WithOutput(os.Stderr))
	bar := progress.AddBar(
		int64(prog.contentLength),

		mpb.PrependDecorators(
			decor.CountersKibiByte("% .2f / % .2f"),
			decor.Percentage(decor.WCSyncSpace),
		),
		mpb.AppendDecorators(
			decor.EwmaETA(decor.ET_STYLE_GO, 90),
			decor.Name(" ] "),
			decor.EwmaSpeed(decor.SizeB1024(0), "% .2f", 60),
		),
	)

	reader, err := bar.ProxyReader(stream)
	if err != nil {
		return err
	}
	defer reader.Close()

	mw := io.MultiWriter(out, prog)
	_, err = io.Copy(mw, reader)
	if err != nil {
		bar.Abort(false)
		progress.Wait()
		return err
	}

	progress.Wait()
	return nil
}
