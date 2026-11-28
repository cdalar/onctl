package cmd

import (
	"context"
	"fmt"
	"os"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

// cloneProject clones url onto the box at dir, on branch, lending it this
// machine's GitHub token for the clone when --github forward (the box's
// helpers read the main session's socket).
func cloneProject(ctx context.Context, box *boxSSH, dir, url, branch string) error {
	fmt.Fprintf(os.Stderr, "Cloning %s on %s...\n", url, box.Name)
	extra, done := forwardGitHub(ctx, box, boxrun.GitHubSocket)
	defer done()
	if err := box.RunWith(ctx, extra, boxrun.CloneScript(url, dir, branch)); err != nil {
		if claudeGitHub == githubOff {
			return fmt.Errorf("cloning %s on %s: %w (a private repository needs --github store, a token kept on the box)", url, box.Name, err)
		}
		return fmt.Errorf("cloning %s on %s: %w", url, box.Name, err)
	}
	fmt.Fprintf(os.Stderr, "On branch %s.\n", branch)
	return nil
}
