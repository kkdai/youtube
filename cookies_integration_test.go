//go:build integration

package youtube

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFakeCookiesNotSignedIn(t *testing.T) {
	cookieFile := filepath.Join(t.TempDir(), "fake-cookies.txt")
	content := "# Netscape HTTP Cookie File\n" +
		".youtube.com\tTRUE\t/\tTRUE\t0\tLOGIN_INFO\tfake-login-info\n" +
		".youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tfake-sapisid\n" +
		".youtube.com\tTRUE\t/\tTRUE\t0\t__Secure-3PAPISID\tfake-3papisid\n"
	require.NoError(t, os.WriteFile(cookieFile, []byte(content), 0o600))

	var client Client
	require.NoError(t, client.SetCookiesFromFile(cookieFile))

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, err := client.GetVideoContext(ctx, "T9lV5-wbPqw")
	skipIfBlocked(t, err)
	require.ErrorIs(t, err, ErrCookiesNotSignedIn)
}
