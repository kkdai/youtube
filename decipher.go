package youtube

import (
	"context"
	"fmt"
	"net/url"

	"github.com/kkdai/youtube/v2/internal/ejs"
)

func (c *Client) decipherURL(ctx context.Context, videoID, playerPath, cipher string) (string, error) {
	params, err := url.ParseQuery(cipher)
	if err != nil {
		return "", err
	}

	uri, err := url.Parse(params.Get("url"))
	if err != nil {
		return "", err
	}
	query := uri.Query()

	sig := params.Get("s")
	sp := params.Get("sp")
	if sp == "" {
		sp = "signature"
	}
	nSig := query.Get("n")

	if sig == "" && nSig == "" {
		return uri.String(), nil
	}

	config, err := c.resolvePlayerConfig(ctx, videoID, playerPath)
	if err != nil {
		return "", err
	}

	player, err := ejs.Preprocess(ctx, config)
	if err != nil {
		return "", fmt.Errorf("unable to preprocess player: %w", err)
	}

	nOut, sigOut, err := player.Solve(ctx, nSig, sig)
	if err != nil {
		return "", fmt.Errorf("unable to solve player challenges: %w", err)
	}

	if sig != "" {
		query.Set(sp, sigOut)
	}
	if nSig != "" {
		query.Set("n", nOut)
	}

	uri.RawQuery = query.Encode()
	return uri.String(), nil
}

// see https://github.com/kkdai/youtube/pull/244
func (c *Client) unThrottle(ctx context.Context, videoID, playerPath, urlString string) (string, error) {
	uri, err := url.Parse(urlString)
	if err != nil {
		return "", err
	}

	query := uri.Query()
	nSig := query.Get("n")
	if nSig == "" {
		return urlString, nil
	}

	// for debugging
	if artifactsFolder != "" {
		writeArtifact("video-"+videoID+".url", []byte(uri.String()))
	}

	config, err := c.resolvePlayerConfig(ctx, videoID, playerPath)
	if err != nil {
		return "", err
	}

	player, err := ejs.Preprocess(ctx, config)
	if err != nil {
		return "", fmt.Errorf("unable to preprocess player: %w", err)
	}

	nOut, _, err := player.Solve(ctx, nSig, "")
	if err != nil {
		return "", fmt.Errorf("unable to decode nSig: %w", err)
	}

	query.Set("n", nOut)
	uri.RawQuery = query.Encode()
	return uri.String(), nil
}
