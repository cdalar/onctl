package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"

	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/spf13/cobra"
)

var claudeFetchCmd = &cobra.Command{
	Use:   "fetch",
	Short: "Fetch the box's branches and uncommitted work as box/*",
	Long: `Fetches every branch of the project on its box into this repository as
box/<branch>, whether or not Claude has pushed it anywhere, plus
box/wip: a commit of the box's uncommitted work (tracked changes and
untracked files that aren't ignored) on top of whatever the box has
checked out. Nothing on the box changes.

  onctl claude fetch
  git log box/fix-auth
  git diff main box/fix-auth
  git show --stat box/wip           # what Claude is in the middle of
  git checkout -b fix-auth box/fix-auth

The box is a git remote named box (root@<box>.box:<project dir>);
onctl claude fetch and push supply the ssh to reach it.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		return claudeFetch(cmd.Context())
	},
}

var claudePushCmd = &cobra.Command{
	Use:   "push [refspec...]",
	Short: "Push local commits to the project on its box",
	Long: `Pushes to the project on its box -- the current branch, or the refspecs
given, as git push would -- so Claude has commits made here: a fix, a
rebase onto the latest main.

Pushing to the branch the box has checked out updates its files too, as
long as Claude has no uncommitted changes there; with some, git refuses
rather than overwrite them. Push to another branch then, or have Claude
commit first.

  onctl claude push                 # the current branch
  onctl claude push main:main`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return claudePush(cmd.Context(), args)
	},
}

func init() {
	claudeCmd.AddCommand(claudeFetchCmd, claudePushCmd)
}

func claudeFetch(ctx context.Context) error {
	t, err := openClaudeGit(ctx)
	if err != nil {
		return err
	}
	defer t.box.Close()
	return boxrun.Fetch(ctx, t.box, t.dir, os.Stderr)
}

func claudePush(ctx context.Context, refspecs []string) error {
	t, err := openClaudeGit(ctx)
	if err != nil {
		return err
	}
	defer t.box.Close()
	return boxrun.Push(ctx, t.box, t.dir, refspecs, os.Stderr)
}

// openClaudeGit opens the project's box for fetch and push: the project
// is a git repository on both sides, with the box set up as its box
// remote.
func openClaudeGit(ctx context.Context) (*claudeTarget, error) {
	dir, err := projectDir()
	if err != nil {
		return nil, err
	}
	if err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--git-dir").Run(); err != nil {
		return nil, fmt.Errorf("%s isn't a git repository", dir)
	}
	t, err := openClaudeBox(ctx, false, false)
	if err != nil {
		return nil, err
	}
	if t.needsCopy {
		t.box.Close()
		return nil, fmt.Errorf("%s doesn't have %s yet -- run onctl claude first", t.name, t.dir)
	}
	if err := boxrun.EnsureRemote(ctx, t.box, t.dir); err != nil {
		t.box.Close()
		return nil, err
	}
	return t, nil
}
