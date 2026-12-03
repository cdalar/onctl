package cmd

import (
	"context"
	"path/filepath"
	"strings"
)

// An ephemeral run -- onctl claude without --keep, --box, --detach or
// --workspace -- gets a box of its own, created for this run and deleted when
// it ends: Claude exits, or setup fails. Not when you detach or the
// connection drops with Claude still running: the box is kept, its
// session going (see runClaude). Before the box goes, its branches and
// uncommitted work are fetched here as box/* (the same as onctl claude
// fetch), so nothing Claude did is lost with it. After boxctl's.

var (
	claudeKeep bool
	// claudeBranch is the branch a generated box works on, set with its
	// name; "" for a kept box, whose branch is onctl/<project>.
	claudeBranch string
)

// ephemeralRun reports whether this run's box is deleted when it ends.
// Call it after resolveWorkspace, which turns --own-box into --box.
func ephemeralRun() bool {
	return !claudeKeep && claudeBox == "" && !claudeDetach && claudeWorkspace == ""
}

// ephemeralBoxName is a fresh box name for this project:
// <project>-<slug>-<id>, the slug from --prompt if there is one (see
// boxName).
func ephemeralBoxName(ctx context.Context, dir string) (boxName, error) {
	return newBoxName(ctx, filepath.Base(dir), claudePrompt)
}

// providerHint is an onctl command line naming the provider when it isn't
// the default.
func providerHint(line string) string {
	if onBoxes() {
		return line
	}
	return "onctl -p " + cloudProvider + " " + strings.TrimPrefix(line, "onctl ")
}
