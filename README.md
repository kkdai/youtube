Download Youtube Video in Golang
==================

[![GitHub license](https://img.shields.io/badge/license-MIT-blue.svg)](https://raw.githubusercontent.com/kkdai/youtube/master/LICENSE)
[![Go Reference](https://pkg.go.dev/badge/github.com/kkdai/youtube.svg)](https://pkg.go.dev/github.com/kkdai/youtube/v2)
[![Build Status](https://github.com/kkdai/youtube/workflows/go/badge.svg?branch=master)](https://github.com/kkdai/youtube/actions)
[![Coverage](https://codecov.io/gh/kkdai/youtube/branch/master/graph/badge.svg)](https://codecov.io/gh/kkdai/youtube)
[![](https://goreportcard.com/badge/github.com/kkdai/youtube)](https://goreportcard.com/badge/github.com/kkdai/youtube)


This package is a Youtube video download package, for more detail refer [https://github.com/ytdl-org/youtube-dl](https://github.com/ytdl-org/youtube-dl) for more download options.

This tool is meant to be used to download CC0 licenced content, we do not support nor recommend using it for illegal activities.

## Overview
  * [Install](#installation)
  * [Usage](#usage)
  * [Example: Download video from \[dotGo 2015 - Rob Pike - Simplicity is Complicated\]](#download-dotGo-2015-rob-pike-video)

## Installation

### Run Manually

```shell
git clone https://github.com/kkdai/youtube.git && cd youtube
go run ./cmd/youtubedr
```

### Install via Go

Please ensure you have installed Go 1.26 or later.

```shell
go install github.com/kkdai/youtube/v2/cmd/youtubedr@latest
```

### Mac

```shell
brew install youtubedr
```

### in Termux
```shell
pkg install youtubedr
```
###  You can also find this package in
- [archlinux](https://aur.archlinux.org/packages/youtubedr/)  (thanks to [cjsthompson](https://github.com/cjsthompson))
- [Termux package](https://github.com/termux/termux-packages/tree/master/packages/youtubedr) (thanks to [kcubeterm](https://github.com/kcubeterm))
- [Homebrew](https://formulae.brew.sh/formula/youtubedr) (thanks to [kkc](https://github.com/kkc))

## Usage

### Use the binary directly
It's really simple to use, just get the video id from youtube url - ex: `https://www.youtube.com/watch?v=rFejpH_tAHM`, the video id is `rFejpH_tAHM`

```shell
youtubedr download rFejpH_tAHM
youtubedr download https://www.youtube.com/watch?v=rFejpH_tAHM
```

`ffmpeg` is required on `PATH` for default video downloads, because YouTube serves separate video and audio streams that `youtubedr` merges automatically. To download a single stream without `ffmpeg`, pass an explicit itag (for example, `-q 140`).

Video IDs can start with a dash (e.g. `-9BsEvS2uHU`), which would otherwise be parsed as a flag.
Put `--` before the ID, after any flags, or pass the full URL instead:

```shell
youtubedr download -q hd720 -- -9BsEvS2uHU
youtubedr download "https://www.youtube.com/watch?v=-9BsEvS2uHU"
```

### Configuration file

Default flag values can be placed in `~/.youtubedr.yaml` (or another file via `--config`), using flag names as keys. Command-line flags always take precedence.

```yaml
quality: hd720
mimetype: avc1
directory: ~/Downloads
log-level: warn
```

### Use this package in your golang program

Please check out the [example_test.go](example_test.go) for example code.

`PlayerParams` optionally sets the opaque `params` value in Innertube Player API requests:

```go
client := youtube.Client{
    PlayerParams: "2AMB",
}
```

An empty value preserves existing behavior. `"2AMB"` has improved media access in some Android-client scenarios; its effect can vary by client and video.


## Example:
 * ### Get information of dotGo-2015-rob-pike video for downloading

    Download video from [dotGo 2015 - Rob Pike - Simplicity is Complicated](https://www.youtube.com/watch?v=rFejpH_tAHM)

    ```
    youtubedr info https://www.youtube.com/watch?v=rFejpH_tAHM

   Title: dotGo 2015 - Rob Pike - Simplicity is Complicated
   Author: dotconferences
   -----available streams-----
   itag:  18 , quality: medium , type: video/mp4; codecs="avc1.42001E, mp4a.40.2"
   itag:  22 , quality:  hd720 , type: video/mp4; codecs="avc1.64001F, mp4a.40.2"
   itag: 137 , quality: hd1080 , type: video/mp4; codecs="avc1.640028"
   itag: 248 , quality: hd1080 , type: video/webm; codecs="vp9"
   ........
    ```
 * ### Download dotGo-2015-rob-pike-video

    Download video from [dotGo 2015 - Rob Pike - Simplicity is Complicated](https://www.youtube.com/watch?v=rFejpH_tAHM)

    ```
    youtubedr download https://www.youtube.com/watch?v=rFejpH_tAHM
    ```

 * ### Download video to specific folder and name

	Download video from [dotGo 2015 - Rob Pike - Simplicity is Complicated](https://www.youtube.com/watch?v=rFejpH_tAHM) to current directory and name the file to simplicity-is-complicated.mp4

	```
	youtubedr download -d ./ -o simplicity-is-complicated.mp4 https://www.youtube.com/watch?v=rFejpH_tAHM
	youtubedr download -o - https://www.youtube.com/watch?v=rFejpH_tAHM | mpv -
	```

 * ### Download video with specific quality and codec

	Download video from [dotGo 2015 - Rob Pike - Simplicity is Complicated](https://www.youtube.com/watch?v=rFejpH_tAHM) with specific quality or codec (`-m` filters by container or codec such as `mp4`, `webm`, `avc1`, `av01`):

	```shell
	youtubedr download -q medium https://www.youtube.com/watch?v=rFejpH_tAHM
	youtubedr download -q hd720 -m avc1 https://www.youtube.com/watch?v=rFejpH_tAHM
	youtubedr download -q hd1080 https://www.youtube.com/watch?v=rFejpH_tAHM
	```


 * ### Download video with specific itag

    Download video from [dotGo 2015 - Rob Pike - Simplicity is Complicated](https://www.youtube.com/watch?v=rFejpH_tAHM)

    ```
    youtubedr download -q 18 https://www.youtube.com/watch?v=rFejpH_tAHM
    ```

 * ### Download a playlist

    Download all videos in a playlist using a playlist URL or playlist ID:

    ```shell
    youtubedr download "https://www.youtube.com/playlist?list=PLqAfPOrmacr963ATEroh67fbvjmTzTEx5"
    youtubedr download PLqAfPOrmacr963ATEroh67fbvjmTzTEx5
    ```

    When `-o` is specified, each video is numbered before the file extension (for example, `-o video.mp4` produces `video-1.mp4`, `video-2.mp4`, ...).

 * ### Download captions

    List available caption languages or download captions as `srt`, `vtt`, or `txt`:

    ```shell
    youtubedr captions --list https://www.youtube.com/watch?v=T9aRN5JkmL8
    youtubedr captions -l en -f srt https://www.youtube.com/watch?v=T9aRN5JkmL8
    youtubedr captions -l en -f vtt -d ./subs https://www.youtube.com/watch?v=T9aRN5JkmL8
    ```

 * ### List video IDs in a playlist and download with xargs

    ```shell
    youtubedr list -f video-ids <playlist> | xargs -n1 youtubedr download --
    ```

## How it works

- Parse the video ID from the URL or argument.
- Fetch video metadata and stream formats from YouTube's Innertube Player API.
- Select the requested video/audio formats by quality, MIME type/codec, language, or itag.
- Download streams in parallel HTTP range chunks, merging video and audio with `ffmpeg` when separate streams are used.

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
