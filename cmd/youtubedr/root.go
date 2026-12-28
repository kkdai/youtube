package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
)

var (
	cfgFile     string
	logLevel    string
	cookiesPath string
)

// rootCmd represents the base command when called without any subcommands
var rootCmd = &cobra.Command{
	Use:   os.Args[0],
	Short: "Youtube downloader written in Golang",
	Long: `This tool is meant to be used to download CC0 licenced content, we do not support nor recommend using it for illegal activities.

Use HTTPS_PROXY, HTTP_PROXY, or ALL_PROXY (also lowercase) to set a proxy for requests to YouTube.
HTTPS_PROXY / HTTP_PROXY take precedence over ALL_PROXY / all_proxy for their respective schemes.
YouTube uses HTTPS, so HTTP_PROXY alone does not affect requests to YouTube.
The proxy type is determined by the proxy URL scheme.
"http", "https", and "socks5" are supported. If the scheme is empty, "http" is assumed.`,
	PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
		v := viper.GetViper()
		if err := loadConfig(v, cfgFile); err != nil {
			return err
		}
		return applyConfigFlags(cmd, v)
	},
}

func init() {
	// Here you will define your flags and configuration settings.
	// Cobra supports persistent flags, which, if defined here,
	// will be global for your application.

	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (default is $HOME/.youtubedr.yaml)")
	rootCmd.PersistentFlags().StringVar(&logLevel, "log-level", "info", "Set log level (error/warn/info/debug)")
	rootCmd.PersistentFlags().StringVar(&cookiesPath, "cookies", "", "path to Netscape cookies file to sign in with TVClient (first download uses ~2 GB RAM and a few seconds of CPU)")
	rootCmd.PersistentFlags().BoolVar(&insecureSkipVerify, "insecure", false, "Skip TLS server certificate verification")
}

// loadConfig reads the config file if present. Missing default config is ignored;
// explicit --config errors and parse errors are returned.
func loadConfig(v *viper.Viper, path string) error {
	if path != "" {
		v.SetConfigFile(path)
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}

		v.AddConfigPath(home)
		v.SetConfigName(".youtubedr")
	}

	if err := v.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if path == "" && errors.As(err, &notFound) {
			return nil
		}
		return err
	}

	fmt.Fprintln(os.Stderr, "Using config file:", v.ConfigFileUsed())
	return nil
}

func applyConfigFlags(cmd *cobra.Command, v *viper.Viper) error {
	var errs []error
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		if f.Changed || f.Name == "config" || !v.InConfig(f.Name) {
			return
		}
		var val string
		if raw := v.Get(f.Name); raw != nil {
			val = fmt.Sprintf("%v", raw)
		}
		if f.Name == "directory" || f.Name == "cookies" {
			expanded, err := expandHomeDir(val)
			if err != nil {
				errs = append(errs, fmt.Errorf("config %q: %w", f.Name, err))
				return
			}
			val = expanded
		}
		if err := cmd.Flags().Set(f.Name, val); err != nil {
			errs = append(errs, fmt.Errorf("config %q: %w", f.Name, err))
		}
	})
	return errors.Join(errs...)
}

func expandHomeDir(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if path == "~" {
		return home, nil
	}
	return filepath.Join(home, path[2:]), nil
}
