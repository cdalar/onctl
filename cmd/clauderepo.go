package cmd

import (
	"fmt"
	"strings"

	boxrun "github.com/cdalar/onctl/pkg/run"

	"github.com/spf13/cobra"
)

// onctl claude --repo owner/name: no project here. A box of the selected
// provider named claude-<name>, the repository's default branch cloned
// from GitHub onto a new branch of its own (onctl/<id>), and Claude
// started in it -- attached, or with --detach. The box is the project's
// box like any other: run with the same --repo again, onctl claude comes
// back to it (the clone isn't made again), and onctl pause/destroy apply.
// After boxctl's --repo, without its goals and ephemeral boxes.

// repoConflicts names the claude flags that make no sense with --repo:
// the ones about a project here, or a box that holds one.
func repoConflicts() []string {
	var conflicts []string
	for _, f := range []struct {
		flag string
		set  bool
	}{
		{"--workspace", claudeWorkspace != ""}, {"--own-box", claudeOwnBox},
		{"--handoff", claudeHandoff != ""}, {"--project", claudeProject != ""},
	} {
		if f.set {
			conflicts = append(conflicts, f.flag)
		}
	}
	return conflicts
}

// runRepo is onctl claude --repo: runClaude's shape, with a clone from
// GitHub on the box in place of a copy from here.
func runRepo(cmd *cobra.Command, args []string) error {
	repo, err := boxrun.ParseRepo(claudeRepo)
	if err != nil {
		return err
	}
	if conflicts := repoConflicts(); len(conflicts) > 0 {
		return fmt.Errorf("--repo clones a repository on a fresh box, so it can't be combined with %s", strings.Join(conflicts, ", "))
	}
	env, apiKey, err := claudeEnv(claudeAuth)
	if err != nil {
		return err
	}
	o := claudeOptions(cmd, env, apiKey, args)
	o.Repos, o.Branch, o.AttachHint = []string{repo}, boxrun.RepoBranch(), repoAttachHint(repo)
	s, err := openSession(cmd.Context(), o)
	if err != nil {
		return err
	}
	defer s.End()
	if err := s.Prepare(cmd.Context()); err != nil {
		return err
	}
	return s.Start(cmd.Context())
}

// repoAttachHint is the command that comes back to a --repo box: the
// same --repo (--box from a directory here would be another project),
// with the same --box when the box was named (the tui names a new one
// each time; --repo alone would go to claude-<name>), naming the
// provider when it isn't the default.
func repoAttachHint(repo string) string {
	hint := "onctl claude --repo " + repo
	if claudeBox != "" {
		hint += " --box " + claudeBox
	}
	if onBoxes() {
		return hint
	}
	return "onctl -p " + cloudProvider + " " + strings.TrimPrefix(hint, "onctl ")
}

func init() {
	claudeCmd.Flags().StringVarP(&claudeRepo, "repo", "R", "", "GitHub repository (owner/name) to clone on a box of its own (claude-<name>), on a new onctl/... branch, instead of copying a project from here")
}
