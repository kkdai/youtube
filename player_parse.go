package youtube

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type playerConfig []byte

var (
	basejsPattern             = regexp.MustCompile(`(/s/player/[A-Za-z0-9_-]+/[A-Za-z0-9._/-]*/base\.js)`)
	signatureTimestampPattern = regexp.MustCompile(`(?:signatureTimestamp|sts)\s*:\s*(\d{5,8})`)
)

func (c *Client) getPlayerConfig(ctx context.Context, videoID string) (playerConfig, error) {
	_, config, err := c.getPlayerConfigWithPath(ctx, videoID)
	return config, err
}

func (c *Client) getPlayerConfigWithPath(ctx context.Context, videoID string) (string, playerConfig, error) {
	embedURL := fmt.Sprintf("https://youtube.com/embed/%s?hl=en", videoID)
	embedBody, err := c.httpGetBodyBytes(ctx, embedURL)
	if err != nil {
		return "", nil, err
	}

	// example: /s/player/f676c671/player_ias.vflset/en_US/base.js
	playerPath := string(basejsPattern.Find(embedBody))
	if playerPath == "" {
		return "", nil, errors.New("unable to find basejs URL in playerConfig")
	}

	config, err := c.getPlayerConfigByPath(ctx, videoID, playerPath)
	if err != nil {
		return "", nil, err
	}

	return playerPath, config, nil
}

func (c *Client) getPlayerConfigByPath(ctx context.Context, videoID, playerPath string) (playerConfig, error) {
	// for debugging
	var artifactName string
	if artifactsFolder != "" {
		parts := strings.SplitN(playerPath, "/", 5)
		if len(parts) >= 4 {
			artifactName = "player-" + parts[3] + ".js"
			linkName := filepath.Join(artifactsFolder, "video-"+videoID+".js")
			if err := os.Symlink(artifactName, linkName); err != nil {
				log.Printf("unable to create symlink %s: %v", linkName, err)
			}
		}
	}

	config := c.playerCache.Get(playerPath)
	if config != nil {
		return config, nil
	}

	config, err := c.httpGetBodyBytes(ctx, "https://youtube.com"+playerPath)
	if err != nil {
		return nil, err
	}

	// for debugging
	if artifactName != "" {
		writeArtifact(artifactName, config)
	}

	c.playerCache.Set(playerPath, config)
	return config, nil
}

func (c *Client) resolvePlayerConfig(ctx context.Context, videoID, playerPath string) (playerConfig, error) {
	if playerPath != "" {
		return c.getPlayerConfigByPath(ctx, videoID, playerPath)
	}
	return c.getPlayerConfig(ctx, videoID)
}

func extractSignatureTimestamp(config playerConfig) (int, error) {
	m := signatureTimestampPattern.FindSubmatch(config)
	if len(m) < 2 {
		return 0, errors.New("unable to find signatureTimestamp in playerConfig")
	}
	sts, err := strconv.Atoi(string(m[1]))
	if err != nil {
		return 0, fmt.Errorf("invalid signatureTimestamp %q: %w", string(m[1]), err)
	}
	return sts, nil
}
