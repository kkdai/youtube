package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

type readmeBlockLine struct {
	lineNum int
	text    string
}

type readmeCodeBlock struct {
	lang      string
	startLine int
	lines     []readmeBlockLine
}

type readmeCommand struct {
	lineNum  int
	rawLine  string
	args     []string
	viaXargs bool
}

func readREADMEBlocks(t *testing.T) []readmeCodeBlock {
	t.Helper()

	data, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	require.NoError(t, err)

	var blocks []readmeCodeBlock
	var current *readmeCodeBlock

	for i, line := range strings.Split(string(data), "\n") {
		lineNum := i + 1
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if current == nil {
				lang := strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
				current = &readmeCodeBlock{lang: lang, startLine: lineNum}
			} else {
				blocks = append(blocks, *current)
				current = nil
			}
			continue
		}
		if current != nil {
			current.lines = append(current.lines, readmeBlockLine{lineNum: lineNum, text: line})
		}
	}
	require.Nil(t, current, "unclosed code fence in README.md")
	return blocks
}

func extractREADMECommands(t *testing.T) []readmeCommand {
	t.Helper()

	var cmds []readmeCommand
	for _, block := range readREADMEBlocks(t) {
		switch block.lang {
		case "", "sh", "shell", "bash", "zsh":
		default:
			continue
		}

		for _, bl := range block.lines {
			line := strings.TrimSpace(bl.text)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}

			for _, seg := range splitPipes(line) {
				tokens, err := splitShellTokens(seg)
				require.NoErrorf(t, err, "README.md:%d: failed to tokenize %q", bl.lineNum, bl.text)
				if len(tokens) == 0 {
					continue
				}

				// Strip leading VAR=VALUE environment assignments.
				for len(tokens) > 0 && isEnvAssignment(tokens[0]) {
					tokens = tokens[1:]
				}
				if len(tokens) == 0 {
					continue
				}

				// Skip installation commands that mention youtubedr as a package argument.
				if tokens[0] == "go" || tokens[0] == "brew" || tokens[0] == "pkg" || tokens[0] == "git" {
					continue
				}

				if tokens[0] == "youtubedr" {
					cmds = append(cmds, readmeCommand{
						lineNum: bl.lineNum,
						rawLine: line,
						args:    tokens[1:],
					})
					continue
				}

				if tokens[0] == "xargs" {
					for idx := 1; idx < len(tokens); idx++ {
						if tokens[idx] == "youtubedr" {
							cmds = append(cmds, readmeCommand{
								lineNum:  bl.lineNum,
								rawLine:  line,
								args:     tokens[idx+1:],
								viaXargs: true,
							})
							break
						}
					}
				}
			}
		}
	}
	return cmds
}

func splitPipes(line string) []string {
	var parts []string
	var cur strings.Builder
	var quote rune
	escaped := false

	for _, r := range line {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && quote != '\'' {
			cur.WriteRune(r)
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			}
			cur.WriteRune(r)
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			cur.WriteRune(r)
			continue
		}
		if r == '|' {
			parts = append(parts, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	if rest := strings.TrimSpace(cur.String()); rest != "" {
		parts = append(parts, rest)
	}
	return parts
}

func splitShellTokens(s string) ([]string, error) {
	var tokens []string
	var cur strings.Builder
	inToken := false
	var quote rune
	escaped := false

	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			inToken = true
			escaped = false
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			inToken = true
			continue
		}
		if r == ' ' || r == '\t' {
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
			continue
		}
		cur.WriteRune(r)
		inToken = true
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, nil
}

func isEnvAssignment(token string) bool {
	eq := strings.IndexByte(token, '=')
	if eq <= 0 {
		return false
	}
	for i := range eq {
		c := token[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		isDigit := c >= '0' && c <= '9' && i > 0
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

type flagSnapshot struct {
	flag    *pflag.Flag
	value   string
	changed bool
}

func snapshotFlags(sets ...*pflag.FlagSet) []flagSnapshot {
	seen := make(map[*pflag.Flag]bool)
	var snaps []flagSnapshot
	for _, fs := range sets {
		if fs == nil {
			continue
		}
		fs.VisitAll(func(f *pflag.Flag) {
			if seen[f] {
				return
			}
			seen[f] = true
			snaps = append(snaps, flagSnapshot{
				flag:    f,
				value:   f.Value.String(),
				changed: f.Changed,
			})
		})
	}
	return snaps
}

func restoreFlags(t *testing.T, snaps []flagSnapshot) {
	t.Helper()
	for _, s := range snaps {
		require.NoError(t, s.flag.Value.Set(s.value))
		s.flag.Changed = s.changed
	}
}

func TestREADMECommands(t *testing.T) {
	cmds := extractREADMECommands(t)
	require.GreaterOrEqual(t, len(cmds), 15, "expected at least 15 youtubedr commands in README.md")

	for _, rc := range cmds {
		cmd, cmdArgs, err := rootCmd.Find(rc.args)
		require.NoErrorf(t, err, "README.md:%d: unknown command in %q", rc.lineNum, rc.rawLine)
		require.NotSamef(t, rootCmd, cmd, "README.md:%d: expected subcommand in %q", rc.lineNum, rc.rawLine)

		// Merge persistent flags into cmd.Flags() just as Cobra does before ParseFlags.
		cmd.InheritedFlags()
		snaps := snapshotFlags(rootCmd.PersistentFlags(), cmd.Flags())

		err = cmd.ParseFlags(cmdArgs)
		if err != nil {
			restoreFlags(t, snaps)
			require.NoErrorf(t, err, "README.md:%d: invalid flags in %q", rc.lineNum, rc.rawLine)
		}

		posArgs := cmd.Flags().Args()
		if rc.viaXargs {
			posArgs = append(posArgs, "dummy-video-id")
		}

		if cmd.Args != nil {
			err = cmd.Args(cmd, posArgs)
			if err != nil {
				restoreFlags(t, snaps)
				require.NoErrorf(t, err, "README.md:%d: invalid args in %q", rc.lineNum, rc.rawLine)
			}
		}

		if cmd.PreRunE != nil {
			err = cmd.PreRunE(cmd, posArgs)
			if err != nil {
				restoreFlags(t, snaps)
				require.NoErrorf(t, err, "README.md:%d: PreRunE failed for %q", rc.lineNum, rc.rawLine)
			}
		}

		restoreFlags(t, snaps)
	}
}

func TestREADMEConfigYAML(t *testing.T) {
	var yamlBlocks []readmeCodeBlock
	for _, block := range readREADMEBlocks(t) {
		if block.lang == "yaml" || block.lang == "yml" {
			yamlBlocks = append(yamlBlocks, block)
		}
	}
	require.NotEmpty(t, yamlBlocks, "expected at least one yaml config block in README.md")

	// Ensure inherited persistent flags are merged onto downloadCmd.
	downloadCmd.InheritedFlags()

	for _, block := range yamlBlocks {
		var content strings.Builder
		for _, bl := range block.lines {
			content.WriteString(bl.text)
			content.WriteByte('\n')
		}

		cfgPath := filepath.Join(t.TempDir(), "youtubedr.yaml")
		require.NoError(t, os.WriteFile(cfgPath, []byte(content.String()), 0o600))

		v := viper.New()
		require.NoErrorf(t, loadConfig(v, cfgPath), "README.md:%d: loadConfig failed", block.startLine)

		keys := v.AllKeys()
		require.NotEmptyf(t, keys, "README.md:%d: yaml config block has no keys", block.startLine)

		for _, key := range keys {
			f := lookupFlag(downloadCmd, key)
			require.NotNilf(t, f, "README.md:%d: unknown config key %q (not a download flag)", block.startLine, key)
		}

		snaps := snapshotFlags(rootCmd.PersistentFlags(), downloadCmd.Flags())
		err := applyConfigFlags(downloadCmd, v)
		restoreFlags(t, snaps)
		require.NoErrorf(t, err, "README.md:%d: applyConfigFlags failed", block.startLine)
	}
}

func lookupFlag(cmd *cobra.Command, name string) *pflag.Flag {
	if f := cmd.Flags().Lookup(name); f != nil {
		return f
	}
	return rootCmd.PersistentFlags().Lookup(name)
}
