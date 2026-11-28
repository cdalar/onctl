package cmd

import (
	"context"
	"errors"
	"fmt"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"os"
	"strings"

	"golang.org/x/term"
)

// GitHub credentials for Claude on a box -- docs/plans/claude-on-the-box.md
// in boxctl-vms. Three modes, by --github:
//
//   - forward (default): while you're attached, a server here answers
//     the box's requests for a token with `gh auth token`, over a Unix
//     socket the attach's ssh forwards to /root/.boxctl/gh.sock. The
//     claude-agent image's git credential helper and gh wrapper read it
//     per call (images/claude-agent in boxctl-vms), so the token is never
//     stored on the box and stops working when you detach.
//   - store: for work that has to go on while you're not attached. A
//     token you paste -- ideally a fine-grained one for just this
//     repository -- is logged in to the box's gh, which also becomes
//     git's credential helper there. It stays on the box until it's
//     destroyed.
//   - off: nothing.

const (
	githubForward = "forward"
	githubStore   = "store"
	githubOff     = "off"
)

// storeGitHubToken logs a token in to gh on the box and makes gh git's
// credential helper there, for --github store. The token comes from
// ONCTL_GITHUB_TOKEN, or is asked for -- never from `gh auth token`,
// which usually reaches every repository you can, and would then sit on
// the box for as long as it exists.
func storeGitHubToken(ctx context.Context, box *boxSSH, repo string) error {
	token := strings.TrimSpace(os.Getenv("ONCTL_GITHUB_TOKEN"))
	if token == "" {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return errors.New("--github store needs a token: set ONCTL_GITHUB_TOKEN")
		}
		fmt.Fprintf(os.Stderr, "--github store keeps a GitHub token on %s until it's destroyed, so give it one that can do little:\n", box.Name)
		fmt.Fprintf(os.Stderr, "a fine-grained token for %s only, with Contents and Pull requests read/write and an expiry\n", repo)
		fmt.Fprintf(os.Stderr, "(https://github.com/settings/personal-access-tokens/new).\nToken: ")
		raw, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return err
		}
		token = strings.TrimSpace(string(raw))
		if token == "" {
			return errors.New("no token given")
		}
	}
	if err := boxrun.StoreGitHubToken(ctx, box, token); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Stored the GitHub token on %s.\n", box.Name)
	return nil
}
