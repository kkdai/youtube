package youtube

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

var errFormatMismatch = errors.New("refreshed format does not match original format")

func (c *Client) backoff(attempt int) time.Duration {
	if c.retryBackoff != nil {
		return c.retryBackoff(attempt)
	}
	return 250 * time.Millisecond << (attempt - 1)
}

type streamURLState struct {
	mu        sync.Mutex
	url       string
	gen       int
	refreshes int
}

func (s *streamURLState) current() (string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.url, s.gen
}

func (s *streamURLState) refresh(
	ctx context.Context,
	seenGen int,
	backoff func(int) time.Duration,
	fetch func(context.Context) (string, error),
) (url string, gen int, refreshed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return "", s.gen, false, err
	}
	if s.gen != seenGen {
		return s.url, s.gen, true, nil
	}
	if s.refreshes >= maxURLRefreshes {
		return "", s.gen, false, nil
	}

	attempt := s.refreshes + 1
	if err := waitBackoff(ctx, backoff(attempt)); err != nil {
		return "", s.gen, false, err
	}

	newURL, err := fetch(ctx)
	if err != nil {
		return "", s.gen, false, err
	}

	s.refreshes++
	s.gen++
	s.url = newURL
	return s.url, s.gen, true, nil
}

func waitBackoff(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) refreshStreamURL(ctx context.Context, videoID string, orig *Format) (string, error) {
	// Invalidate cached visitorId so innertube issues a fresh playback session
	// instead of reusing a visitor bucket that triggers googlevideo 403s.
	c.visitorId.value = ""

	refreshedVideo, err := c.videoFromID(ctx, videoID)
	if err != nil {
		return "", err
	}

	matched := findMatchingFormat(refreshedVideo.Formats, orig)
	if matched == nil {
		return "", errFormatMismatch
	}

	return c.GetStreamURLContext(ctx, refreshedVideo, matched)
}

func findMatchingFormat(formats FormatList, orig *Format) *Format {
	for i := range formats {
		if formatsMatch(orig, &formats[i]) {
			return &formats[i]
		}
	}
	return nil
}

func formatsMatch(a, b *Format) bool {
	return a.ItagNo == b.ItagNo &&
		a.ContentLength == b.ContentLength &&
		a.LastModified == b.LastModified &&
		audioTrackID(a) == audioTrackID(b)
}

func audioTrackID(f *Format) string {
	if f.AudioTrack == nil {
		return ""
	}
	return f.AudioTrack.ID
}

func isRetryableChunkError(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrRateLimited) {
		return false
	}

	var statusErr ErrUnexpectedStatusCode
	if errors.As(err, &statusErr) {
		return int(statusErr) >= http.StatusInternalServerError && int(statusErr) <= 599
	}

	return true
}

func (c *Client) downloadChunkWithRetry(
	ctx context.Context,
	state *streamURLState,
	refreshFn func(context.Context) (string, error),
	chunk *chunk,
) error {
	transientRetries := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		streamURL, gen := state.current()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, streamURL, nil)
		if err != nil {
			return err
		}

		err = c.downloadChunk(req, chunk)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}

		var statusErr ErrUnexpectedStatusCode
		if errors.As(err, &statusErr) && int(statusErr) == http.StatusForbidden && refreshFn != nil {
			_, _, refreshed, rerr := state.refresh(ctx, gen, c.backoff, refreshFn)
			if rerr != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return err
			}
			if !refreshed {
				return err
			}
			transientRetries = 0
			continue
		}

		if isRetryableChunkError(err) && transientRetries < maxChunkRetries {
			transientRetries++
			if werr := waitBackoff(ctx, c.backoff(transientRetries)); werr != nil {
				return werr
			}
			continue
		}

		return err
	}
}
