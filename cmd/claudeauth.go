package cmd

import (
	"bufio"
	"errors"
	"fmt"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var claudeLoginCmd = &cobra.Command{
	Use:   "login",
	Short: "Save a Claude token so Claude on every box is logged in",
	Long: `Saves a long-lived Claude token here, so Claude on every box onctl
claude starts is logged in without /login. It runs claude setup-token (a
browser approval, for a Pro, Max, Team or Enterprise plan) and asks you
to paste the token it prints; or pipe a token in.

The token goes in ~/.onctl/claude/` + boxrun.ClaudeTokenFile + ` (mode 0600). Each box's Claude gets it in its environment when it starts,
never on its disk. It can only make model requests: Remote Control and
claude.ai connectors don't work with it -- use --claude-auth login on a
box that needs them.`,
	Args: cobra.NoArgs,
	RunE: func(_ *cobra.Command, _ []string) error {
		token, err := readClaudeToken()
		if err != nil {
			return err
		}
		where, err := boxrun.SaveClaudeToken(token)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "Saved (%s). Claude on every box onctl agent starts is now logged in.\n", where)
		return nil
	},
}

var claudeLogoutCmd = &cobra.Command{
	Use:   "logout",
	Short: "Forget the saved Claude token",
	Args:  cobra.NoArgs,
	RunE: func(_ *cobra.Command, _ []string) error {
		boxrun.RemoveClaudeToken()
		fmt.Fprintln(os.Stderr, "Forgot the saved Claude token. Boxes already running Claude keep it until that Claude exits.")
		return nil
	},
}

func init() {
	claudeCmd.AddCommand(claudeLoginCmd, claudeLogoutCmd)
}

// readClaudeToken gets a token to save: piped in, or made with claude
// setup-token and pasted back.
func readClaudeToken() (string, error) {
	var raw string
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		data, err := io.ReadAll(bufio.NewReader(os.Stdin))
		if err != nil {
			return "", err
		}
		raw = string(data)
	} else {
		if _, err := exec.LookPath("claude"); err == nil {
			fmt.Fprintln(os.Stderr, "Running claude setup-token -- approve it in the browser, then come back here.")
			c := exec.Command("claude", "setup-token")
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
			if err := c.Run(); err != nil {
				return "", fmt.Errorf("claude setup-token: %w", err)
			}
		} else {
			fmt.Fprintln(os.Stderr, "Make a token with claude setup-token (on any machine with Claude Code).")
		}
		fmt.Fprint(os.Stderr, "Paste the token: ")
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		if err != nil {
			fmt.Fprintln(os.Stderr)
			return "", err
		}
		raw = string(b)
		fmt.Fprintln(os.Stderr, maskToken(strings.TrimSpace(raw)))
	}
	token := strings.TrimSpace(raw)
	if !boxrun.ClaudeTokenPattern.MatchString(token) {
		return "", errors.New("that doesn't look like a token")
	}
	if !strings.HasPrefix(token, "sk-ant-") {
		fmt.Fprintln(os.Stderr, "warning: Claude tokens start with sk-ant-; saving it anyway.")
	}
	return token, nil
}

// maskToken is token with all but its start and end as stars, to show
// back to whoever pasted it: enough to tell which token it is and that
// all of it arrived, not enough to use. A short one is all stars.
func maskToken(token string) string {
	const start, end = 12, 4
	if len(token) < 2*(start+end) {
		return strings.Repeat("*", len(token))
	}
	return token[:start] + strings.Repeat("*", len(token)-start-end) + token[len(token)-end:]
}
