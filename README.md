Download Youtube Video in Golang
==================

[![GitHub license](https://img.shields.io/badge/license-MIT-blue.svg)](https://raw.githubusercontent.com/kkdai/youtube/master/LICENSE)
[![Go Reference](https://pkg.go.dev/badge/github.com/kkdai/youtube.svg)](https://pkg.go.dev/github.com/kkdai/youtube/v2)
[![Build Status](https://github.com/kkdai/youtube/workflows/go/badge.svg?branch=master)](https://github.com/kkdai/youtube/actions)
[![Coverage](https://codecov.io/gh/kkdai/youtube/branch/master/graph/badge.svg)](https://codecov.io/gh/kkdai/youtube)
[![](https://goreportcard.com/badge/github.com/kkdai/youtube)](https://goreportcard.com/badge/github.com/kkdai/youtube)

This package and the `youtubedr` CLI download YouTube videos, audio, captions, and playlists. They do not support search, comments, or channel browsing.

This tool is meant to be used to download CC0 licenced content, we do not support nor recommend using it for illegal activities.

## Overview
* [Installation](#installation)
  * [Install ffmpeg](#install-ffmpeg)
* [Usage](#usage)
  * [Configuration file](#configuration-file)
  * [Proxy](#proxy)
  * [Use this package in Go](#use-this-package-in-go)
* [Examples](#examples)
* [How it works](#how-it-works)

## Installation

### Run manually

```shell
git clone https://github.com/kkdai/youtube.git && cd youtube
go run ./cmd/youtubedr
```

### Install with Go

Install Go 1.26 or later, then run:

```shell
go install github.com/kkdai/youtube/v2/cmd/youtubedr@latest
```

### Install on macOS

```shell
brew install youtubedr
```

### Install in Termux

```shell
pkg install youtubedr
```

### Community packages

- [Arch Linux AUR](https://aur.archlinux.org/packages/youtubedr/) (thanks to [cjsthompson](https://github.com/cjsthompson))
- [Termux package](https://github.com/termux/termux-packages/tree/master/packages/youtubedr) (thanks to [kcubeterm](https://github.com/kcubeterm))
- [Homebrew formula](https://formulae.brew.sh/formula/youtubedr) (thanks to [kkc](https://github.com/kkc))

### Install ffmpeg

YouTube serves separate video and audio streams for most videos, so `youtubedr` uses `ffmpeg` to merge them into one file.

- macOS:
  ```shell
  brew install ffmpeg
  ```
- Debian or Ubuntu:
  ```shell
  sudo apt install ffmpeg
  ```
- Windows:
  ```shell
  winget install Gyan.FFmpeg
  ```

Verify the installation:

```shell
ffmpeg -version
```

## Usage

### Use the binary

Pass a YouTube video ID or a quoted watch URL to `youtubedr download`:

```shell
youtubedr download rFejpH_tAHM
youtubedr download "https://www.youtube.com/watch?v=rFejpH_tAHM"
```

Default video downloads require `ffmpeg` on `PATH` (see [Install ffmpeg](#install-ffmpeg)). To download a single stream without `ffmpeg`, pass an explicit numeric itag such as `-q 140`.

Video IDs can start with a dash (for example, `-9BsEvS2uHU`), which the CLI would otherwise parse as a flag. Put `--` before the ID, or pass the full URL in quotes:

```shell
youtubedr download -q hd720 -- -9BsEvS2uHU
youtubedr download "https://www.youtube.com/watch?v=-9BsEvS2uHU"
```

### Configuration file

Place default flag values in `~/.youtubedr.yaml` (or pass another path with `--config`). Use flag names as keys. Command-line flags always take precedence. The `mimetype` setting is ignored when `-q` (or `quality`) is a numeric itag.

```yaml
quality: hd720
mimetype: avc1
directory: ~/Downloads
log-level: warn
```

### Proxy

All requests to YouTube use HTTPS, so set `HTTPS_PROXY` or `ALL_PROXY` (or their lowercase forms `https_proxy` and `all_proxy`). Setting `HTTP_PROXY` alone does not affect YouTube requests. `ALL_PROXY` is used as a fallback for any scheme without its own proxy variable (`HTTPS_PROXY` takes precedence for HTTPS, and `HTTP_PROXY` takes precedence for HTTP).

The proxy URL scheme selects the protocol: `http`, `https`, and `socks5` are supported. When you omit the scheme, `http` is assumed.

```shell
HTTPS_PROXY=http://127.0.0.1:8080 youtubedr download "https://www.youtube.com/watch?v=rFejpH_tAHM"
```

When you use this repository as a Go package, configure a proxy through `Client.HTTPClient` with a custom `http.Transport`.

### Use this package in Go

See [example_test.go](example_test.go) for usage examples.

`PlayerParams` sets the optional opaque `params` field in Innertube Player API requests:

```go
client := youtube.Client{
	PlayerParams: "2AMB",
}
```

Leave `PlayerParams` empty for default behavior. The default client is `VisionOSClient`, and the effect of `PlayerParams` varies by client and video.

## Examples

All examples below use [dotGo 2015 - Rob Pike - Simplicity is Complicated](https://www.youtube.com/watch?v=rFejpH_tAHM) unless noted otherwise.

### Inspect available formats

```shell
youtubedr info "https://www.youtube.com/watch?v=rFejpH_tAHM"
```

Example output (excerpt):

```text
Title:       dotGo 2015 - Rob Pike - Simplicity is Complicated
Author:      dotconferences
Duration:    23m11s

+------+-----+---------+---------+----------+-----------+---------+-----------------------------------+----------+
| ITAG | FPS |  VIDEO  |  AUDIO  |  AUDIO   | SIZE [MB] | BITRATE |             MIMETYPE              | LANGUAGE |
|      |     | QUALITY | QUALITY | CHANNELS |           |         |                                   |          |
+------+-----+---------+---------+----------+-----------+---------+-----------------------------------+----------+
|  137 |  25 | 1080p   |         |        0 |     263.8 | 1590889 | video/mp4; codecs="avc1.640028"   |          |
|  136 |  25 | 720p    |         |        0 |     125.8 |  758852 | video/mp4; codecs="avc1.64001F"   |          |
|  ... |     |         |         |          |           |         |                                   |          |
|  134 |  25 | 360p    |         |        0 |      29.9 |  180300 | video/mp4; codecs="avc1.4D401E"   |          |
|  ... |     |         |         |          |           |         |                                   |          |
|  251 |   0 |         | medium  |        2 |      17.6 |  105946 | audio/webm; codecs="opus"         |          |
|  140 |   0 |         | medium  |        2 |      21.5 |  129475 | audio/mp4; codecs="mp4a.40.2"     |          |
|  ... |     |         |         |          |           |         |                                   |          |
+------+-----+---------+---------+----------+-----------+---------+-----------------------------------+----------+
```

### Download a video

```shell
youtubedr download "https://www.youtube.com/watch?v=rFejpH_tAHM"
```

### Choose output directory, filename, or stdout

Write to a specific directory and filename, or pass `-o -` to stream to stdout:

```shell
youtubedr download -d ./ -o simplicity-is-complicated.mp4 "https://www.youtube.com/watch?v=rFejpH_tAHM"
youtubedr download -o - "https://www.youtube.com/watch?v=rFejpH_tAHM" | mpv -
```

### Choose quality and codec

Use `-q` for quality and `-m` to filter by container or codec (such as `mp4`, `webm`, `avc1`, or `av01`):

```shell
youtubedr download -q medium "https://www.youtube.com/watch?v=rFejpH_tAHM"
youtubedr download -q hd720 -m avc1 "https://www.youtube.com/watch?v=rFejpH_tAHM"
youtubedr download -q hd1080 "https://www.youtube.com/watch?v=rFejpH_tAHM"
```

### Download a single stream by itag

Passing a numeric itag downloads only that single stream without merging. Run `youtubedr info` to find available itags, then pass one to `-q` (for example, `140` for `audio/mp4`):

```shell
youtubedr info "https://www.youtube.com/watch?v=rFejpH_tAHM"
youtubedr download -q 140 "https://www.youtube.com/watch?v=rFejpH_tAHM"
```

### Download a playlist

Pass a quoted playlist URL or a playlist ID:

```shell
youtubedr download "https://www.youtube.com/playlist?list=PLqAfPOrmacr963ATEroh67fbvjmTzTEx5"
youtubedr download PLqAfPOrmacr963ATEroh67fbvjmTzTEx5
```

When you specify `-o`, each video is numbered before the file extension (for example, `-o video.mp4` produces `video-1.mp4` and `video-2.mp4`).

### Download captions

List available caption languages or download captions as `srt`, `vtt`, or `txt`:

```shell
youtubedr captions --list "https://www.youtube.com/watch?v=T9aRN5JkmL8"
youtubedr captions -l en -f srt "https://www.youtube.com/watch?v=T9aRN5JkmL8"
youtubedr captions -l en -f vtt -d ./subs "https://www.youtube.com/watch?v=T9aRN5JkmL8"
```

### List playlist video IDs and download with xargs

```shell
youtubedr list -f video-ids <playlist> | xargs -n1 youtubedr download --
```

## How it works

- Parse the video ID from the URL or argument.
- Fetch video metadata and stream formats from YouTube's Innertube Player API.
- Select the requested video and audio formats by quality, MIME type, language, or itag.
- Download streams in parallel HTTP range chunks and merge separate video and audio streams with `ffmpeg`.

## Inspired
- [https://github.com/ytdl-org/youtube-dl](https://github.com/ytdl-org/youtube-dl)
- [https://github.com/lepidosteus/youtube-dl](https://github.com/lepidosteus/youtube-dl)
- [拆解 Youtube 影片下載位置](http://hkgoldenmra.blogspot.tw/2013/05/youtube.html)
- [iawia002/annie](https://github.com/iawia002/annie)
- [How to get url from obfuscate video info: youtube video downloader with php](https://stackoverflow.com/questions/60607291/youtube-video-downloader-with-php)

## Project52
It is one of my [project 52](https://github.com/kkdai/project52).

## License
This package is licensed under MIT license. See LICENSE for details.
