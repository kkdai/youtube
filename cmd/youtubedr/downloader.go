package main

import (
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"log/slog"

	"github.com/spf13/pflag"
	"golang.org/x/net/http/httpproxy"

	"github.com/kkdai/youtube/v2"
	ytdl "github.com/kkdai/youtube/v2/downloader"
)

var (
	insecureSkipVerify bool   // skip TLS server validation
	outputQuality      string // itag number or quality string
	mimetype           string
	language           string
	downloader         *ytdl.Downloader
)

func addVideoSelectionFlags(flagSet *pflag.FlagSet) {
	flagSet.StringVarP(&outputQuality, "quality", "q", "medium", "The itag number or quality label (hd720, medium)")
	flagSet.StringVarP(&mimetype, "mimetype", "m", "", "Mime-Type to filter (mp4, webm, av01, avc1) - applicable if --quality used is quality label")
	flagSet.StringVarP(&language, "language", "l", "", "Language to filter")
}

func getDownloader() *ytdl.Downloader {
	if downloader != nil {
		return downloader
	}

	proxyFunc := proxyConfigFromEnvironment().ProxyFunc()
	httpTransport := &http.Transport{
		// Proxy: http.ProxyFromEnvironment() does not work. Why?
		Proxy: func(r *http.Request) (uri *url.URL, err error) {
			return proxyFunc(r.URL)
		},
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ForceAttemptHTTP2:     true,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
	}

	youtube.SetLogLevel(logLevel)

	if insecureSkipVerify {
		youtube.Logger.Info("Skip server certificate verification")
		httpTransport.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true,
		}
	}

	downloader = &ytdl.Downloader{
		OutputDir: outputDir,
	}
	downloader.HTTPClient = &http.Client{Transport: httpTransport}
	downloader.ChunkSize = youtube.Size2Mb
	downloader.MaxRoutines = 4

	// load cookies
	if cookiesPath != "" {
		if err := downloader.SetCookiesFromFile(cookiesPath); err != nil {
			slog.Error("unable to read cookie file", "error", err)
			os.Exit(1)
		}
	}

	return downloader
}

func getVideoWithFormat(videoID string) (*youtube.Video, *youtube.Format, error) {
	dl := getDownloader()
	video, err := dl.GetVideo(videoID)
	if err != nil {
		return nil, nil, err
	}

	format, err := selectFormat(video.Formats, outputQuality, mimetype, language)
	if err != nil {
		return nil, nil, err
	}

	return video, format, nil
}

func selectFormat(formats youtube.FormatList, quality, mimetype, language string) (*youtube.Format, error) {
	itag, _ := strconv.Atoi(quality)

	if language != "" {
		formats = formats.Select(func(f youtube.Format) bool {
			if strings.HasPrefix(f.MimeType, "video/") && f.AudioChannels == 0 {
				return true
			}
			return f.LanguageDisplayName() == language
		})
	}
	if mimetype != "" && itag == 0 {
		formats = formats.Type(mimetype)
	}
	if quality != "" {
		formats = formats.Quality(quality)
	}
	if itag > 0 {
		formats = formats.Itag(itag)
	}
	// Prefer a muxed video+audio format when available.
	if itag == 0 && !strings.HasPrefix(quality, "hd") {
		if muxed := formats.Type("video").WithAudioChannels(); len(muxed) > 0 {
			formats = muxed
		}
	}
	if len(formats) == 0 {
		return nil, fmt.Errorf("unable to find the specified format")
	}

	formats.Sort()

	// select the first format
	return &formats[0], nil
}

func proxyConfigFromEnvironment() *httpproxy.Config {
	cfg := httpproxy.FromEnvironment()
	if all := firstEnv("ALL_PROXY", "all_proxy"); all != "" {
		if cfg.HTTPProxy == "" {
			cfg.HTTPProxy = all
		}
		if cfg.HTTPSProxy == "" {
			cfg.HTTPSProxy = all
		}
	}

	return cfg
}

func firstEnv(keys ...string) string {
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			return value
		}
	}

	return ""
}
