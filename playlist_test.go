package youtube

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestYoutube_extractPlaylistID(t *testing.T) {
	tests := []struct {
		name          string
		url           string
		expectedID    string
		expectedError error
	}{
		{
			"pass-1",
			"https://www.youtube.com/watch?v=9UL390els7M&list=PLqAfPOrmacr963ATEroh67fbvjmTzTEx5",
			"PLqAfPOrmacr963ATEroh67fbvjmTzTEx5",
			nil,
		},

		{
			"pass-2",
			"PLqAfPOrmacr963ATEroh67fbvjmTzTEx5",
			"PLqAfPOrmacr963ATEroh67fbvjmTzTEx5",
			nil,
		},
		{
			"pass-3",
			"&list=PLqAfPOrmacr963ATEroh67fbvjmTzTEx5",
			"PLqAfPOrmacr963ATEroh67fbvjmTzTEx5",
			nil,
		},
		{
			"pass-4 (extra params)",
			"https://www.youtube.com/watch?v=9UL390els7M&list=PLqAfPOrmacr963ATEroh67fbvjmTzTEx5&foo=bar&baz=babar",
			"PLqAfPOrmacr963ATEroh67fbvjmTzTEx5",
			nil,
		},
		{
			"pass-5",
			"https://www.youtube.com/watch?v=-T4THwne8IE&list=RD-T4THwne8IE",
			"RD-T4THwne8IE",
			nil,
		},
		{
			"pass-6-43-char-id",
			"RDCLAK5uy_nHSqCJjDrW9HBhCNdF6tWPdnOMngOv0wA",
			"RDCLAK5uy_nHSqCJjDrW9HBhCNdF6tWPdnOMngOv0wA",
			nil,
		},
		{
			"pass-7-43-char-url",
			"https://www.youtube.com/playlist?list=RDCLAK5uy_nHSqCJjDrW9HBhCNdF6tWPdnOMngOv0wA",
			"RDCLAK5uy_nHSqCJjDrW9HBhCNdF6tWPdnOMngOv0wA",
			nil,
		},
		{
			"pass-8-64-char-id",
			"PL12345678901234567890123456789012345678901234567890123456789012",
			"PL12345678901234567890123456789012345678901234567890123456789012",
			nil,
		},
		{
			"fail-1-playlist-id-65-char",
			"https://www.youtube.com/watch?v=9UL390els7M&list=PL123456789012345678901234567890123456789012345678901234567890123", "",
			ErrInvalidPlaylist,
		},
		{
			"fail-2",
			"", "",
			ErrInvalidPlaylist,
		},
		{
			"fail-3",
			"awevqevqwev", "",
			ErrInvalidPlaylist,
		},
	}

	for _, v := range tests {
		t.Run(v.name, func(t *testing.T) {
			id, err := extractPlaylistID(v.url)

			assert.Equal(t, v.expectedError, err)
			assert.Equal(t, v.expectedID, id)
		})
	}
}

func TestGetPlaylistUsesAndroidForVisionOS(t *testing.T) {
	client := Client{}
	var clientNames []string
	var keys []string

	client.HTTPClient = playerParamsHTTPClient(t, func(req *http.Request) string {
		require.Equal(t, "/youtubei/v1/browse", req.URL.Path)
		keys = append(keys, req.URL.Query().Get("key"))

		var data innertubeRequest
		require.NoError(t, json.NewDecoder(req.Body).Decode(&data))
		clientNames = append(clientNames, data.Context.Client.ClientName)

		if len(clientNames) == 1 {
			return `{
				"metadata": {"playlistHeaderRenderer": {"title": "Test playlist"}},
				"contents": {"singleColumnBrowseResultsRenderer": {"tabs": [{"tabRenderer": {"content": {
					"sectionListRenderer": {"contents": [{"playlistVideoListRenderer": {"contents": [
						{"playlistVideoRenderer": {"videoId": "first-video"}},
						{"continuationItemRenderer": {"continuationEndpoint": {"continuationCommand": {"token": "next-page"}}}}
					]}}]}
				}}}]}}
			}`
		}
		return `{"onResponseReceivedActions":[{"appendContinuationItemsAction":{"continuationItems":[
			{"playlistVideoRenderer":{"videoId":"second-video"}}
		]}}]}`
	})

	playlist, err := client.GetPlaylist("PL59FEE129ADFF2B12")
	require.NoError(t, err)
	require.Len(t, playlist.Videos, 2)
	require.Equal(t, []string{"ANDROID", "ANDROID"}, clientNames)
	require.Equal(t, []string{AndroidClient.Key, AndroidClient.Key}, keys)
	require.Same(t, &DefaultClient, client.client)
	require.Equal(t, VisionOSClient, DefaultClient)
	require.Equal(t, "test-visitor", client.visitorId.value)
	require.NotEmpty(t, client.consentID)

	t.Run("custom client preserved", func(t *testing.T) {
		custom := Client{client: &WebClient}
		var gotName string
		custom.HTTPClient = playerParamsHTTPClient(t, func(req *http.Request) string {
			var data innertubeRequest
			require.NoError(t, json.NewDecoder(req.Body).Decode(&data))
			gotName = data.Context.Client.ClientName
			return `{
				"metadata": {"playlistHeaderRenderer": {"title": "Test playlist"}},
				"contents": {"singleColumnBrowseResultsRenderer": {"tabs": [{"tabRenderer": {"content": {
					"sectionListRenderer": {"contents": [{"playlistVideoListRenderer": {"contents": [
						{"playlistVideoRenderer": {"videoId": "first-video"}}
					]}}]}
				}}}]}}
			}`
		})

		pl, err := custom.GetPlaylist("PL59FEE129ADFF2B12")
		require.NoError(t, err)
		require.Len(t, pl.Videos, 1)
		require.Equal(t, WebClient.Name, gotName)
		require.Same(t, &WebClient, custom.client)
	})
}
