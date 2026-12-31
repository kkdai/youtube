package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestApplyConfigFlags(t *testing.T) {
	t.Setenv("LANGUAGE", "zh_TW")

	cfgPath := filepath.Join(t.TempDir(), "youtubedr.yaml")
	cfgContent := `
quality: hd720
mimetype: avc1
directory: /tmp/yt
format: json
log-level: debug
insecure: true
`
	require.NoError(t, os.WriteFile(cfgPath, []byte(cfgContent), 0o600))

	v := viper.New()
	v.SetConfigFile(cfgPath)
	require.NoError(t, v.ReadInConfig())

	var gotQuality, gotMime, gotLang, gotDir, gotFormat, gotLog string
	var gotInsecure bool

	root := &cobra.Command{
		Use: "youtubedr",
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			return applyConfigFlags(cmd, v)
		},
	}
	root.PersistentFlags().StringVar(&gotLog, "log-level", "info", "")
	root.PersistentFlags().BoolVar(&gotInsecure, "insecure", false, "")

	sub := &cobra.Command{
		Use: "sub",
		PreRunE: func(_ *cobra.Command, _ []string) error {
			if gotFormat != "json" && gotFormat != "plain" {
				return errInvalidFormat(gotFormat)
			}
			return nil
		},
		RunE: func(_ *cobra.Command, _ []string) error { return nil },
	}
	sub.Flags().StringVarP(&gotQuality, "quality", "q", "medium", "")
	sub.Flags().StringVarP(&gotMime, "mimetype", "m", "", "")
	sub.Flags().StringVarP(&gotLang, "language", "l", "", "")
	sub.Flags().StringVarP(&gotDir, "directory", "d", ".", "")
	sub.Flags().StringVarP(&gotFormat, "format", "f", "plain", "")
	root.AddCommand(sub)

	// CLI flag (-q 1080p) overrides config; unset flags take config values; env LANGUAGE is ignored.
	root.SetArgs([]string{"sub", "-q", "1080p"})
	require.NoError(t, root.Execute())

	require.Equal(t, "1080p", gotQuality)
	require.Equal(t, "avc1", gotMime)
	require.Equal(t, "", gotLang)
	require.Equal(t, "/tmp/yt", gotDir)
	require.Equal(t, "json", gotFormat)
	require.Equal(t, "debug", gotLog)
	require.True(t, gotInsecure)
}

func TestApplyConfigFlags_InvalidValue(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "youtubedr.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte("insecure: notabool\n"), 0o600))

	v := viper.New()
	v.SetConfigFile(cfgPath)
	require.NoError(t, v.ReadInConfig())

	var gotInsecure bool
	cmd := &cobra.Command{Use: "test"}
	cmd.Flags().BoolVar(&gotInsecure, "insecure", false, "")

	err := applyConfigFlags(cmd, v)
	require.Error(t, err)
	require.Contains(t, err.Error(), "insecure")
}

func TestApplyConfigFlags_PreRunEChecksFormatAfterConfig(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "youtubedr.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte("format: invalid\n"), 0o600))

	v := viper.New()
	v.SetConfigFile(cfgPath)
	require.NoError(t, v.ReadInConfig())

	origFormat := outputFormat
	t.Cleanup(func() { outputFormat = origFormat })
	outputFormat = outputFormatPlain

	root := &cobra.Command{
		Use: "youtubedr",
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			return applyConfigFlags(cmd, v)
		},
	}
	sub := &cobra.Command{
		Use: "info",
		PreRunE: func(_ *cobra.Command, _ []string) error {
			return checkOutputFormat()
		},
		RunE: func(_ *cobra.Command, _ []string) error { return nil },
	}
	addFormatFlag(sub.Flags())
	root.AddCommand(sub)

	root.SetArgs([]string{"info"})
	err := root.Execute()
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid output format: invalid")
}

func TestApplyConfigFlags_DirectoryExpandsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	cfgPath := filepath.Join(t.TempDir(), "youtubedr.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte("directory: ~/Downloads\ncookies: ~/cookies.txt\nmimetype: ~/not-a-dir\n"), 0o600))

	v := viper.New()
	v.SetConfigFile(cfgPath)
	require.NoError(t, v.ReadInConfig())

	var gotDir, gotCookies, gotMime string
	cmd := &cobra.Command{Use: "download"}
	cmd.Flags().StringVarP(&gotDir, "directory", "d", ".", "")
	cmd.Flags().StringVar(&gotCookies, "cookies", "", "")
	cmd.Flags().StringVarP(&gotMime, "mimetype", "m", "", "")

	require.NoError(t, applyConfigFlags(cmd, v))
	require.Equal(t, filepath.Join(home, "Downloads"), gotDir)
	require.Equal(t, filepath.Join(home, "cookies.txt"), gotCookies)
	require.Equal(t, "~/not-a-dir", gotMime)
}

func TestApplyConfigFlags_CookiesFlagOverridesConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	cfgPath := filepath.Join(t.TempDir(), "youtubedr.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte("cookies: ~/from-config.txt\n"), 0o600))

	v := viper.New()
	v.SetConfigFile(cfgPath)
	require.NoError(t, v.ReadInConfig())

	var gotCookies string
	root := &cobra.Command{
		Use: "youtubedr",
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			return applyConfigFlags(cmd, v)
		},
	}
	root.PersistentFlags().StringVar(&gotCookies, "cookies", "", "")
	sub := &cobra.Command{
		Use:  "info",
		RunE: func(_ *cobra.Command, _ []string) error { return nil },
	}
	root.AddCommand(sub)

	root.SetArgs([]string{"info", "--cookies", "/explicit/cookies.txt"})
	require.NoError(t, root.Execute())
	require.Equal(t, "/explicit/cookies.txt", gotCookies)
}

func TestLoadConfig(t *testing.T) {
	t.Run("missing default config is ignored", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		v := viper.New()
		require.NoError(t, loadConfig(v, ""))
	})

	t.Run("invalid YAML in default config returns error", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		require.NoError(t, os.WriteFile(filepath.Join(home, ".youtubedr.yaml"), []byte(":\n\tbad: [yaml\n"), 0o600))

		v := viper.New()
		require.Error(t, loadConfig(v, ""))
	})

	t.Run("missing explicit config returns error", func(t *testing.T) {
		v := viper.New()
		require.Error(t, loadConfig(v, filepath.Join(t.TempDir(), "missing.yaml")))
	})

	t.Run("invalid YAML in explicit config returns error", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "bad.yaml")
		require.NoError(t, os.WriteFile(cfgPath, []byte(":\n\tbad: [yaml\n"), 0o600))

		v := viper.New()
		require.Error(t, loadConfig(v, cfgPath))
	})
}
