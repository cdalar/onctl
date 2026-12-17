package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/forge"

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
//   - store: for work that has to go on while you're not attached. This
//     terminal's token (githubToken) is logged in to the box's gh, which
//     also becomes git's credential helper there. It stays on the box
//     until it's destroyed.
//   - off: nothing.

const (
	githubForward = "forward"
	githubStore   = "store"
	githubOff     = "off"
)

// githubToken is the token --github store keeps on the box: this
// terminal's, as it is -- ONCTL_GITHUB_TOKEN, else `gh auth token` -- or,
// with neither, one asked for. Without --egress there's no proxy to keep
// it off the box, so it is the one you work with here; with --egress the
// proxy holds it and the box never sees it.
func githubToken(box, repo string) (string, error) {
	if token := strings.TrimSpace(os.Getenv("ONCTL_GITHUB_TOKEN")); token != "" {
		return token, nil
	}
	if token, err := ghAuthToken(); err == nil && token != "" {
		return token, nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("%s needs a GitHub token: log in with gh auth login, or set ONCTL_GITHUB_TOKEN", box)
	}
	fmt.Fprintf(os.Stderr, "%s needs a GitHub token for %s (gh isn't logged in here), kept there until it's destroyed.\nToken: ", box, repo)
	raw, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return "", errors.New("no token given")
	}
	return token, nil
}

// ghAuthToken is gh's token on this machine. A variable for tests.
var ghAuthToken = func() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return forge.GitHubToken(ctx, "github.com")
}
