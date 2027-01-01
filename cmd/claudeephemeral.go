package cmd

import (
	"context"
	"path/filepath"
	"strings"
)

// An ephemeral run -- onctl agent without --keep, --box, --detach or
// --workspace -- gets a box of its own, created for this run and deleted when
// it ends: Claude exits, or setup fails. Not when you detach or the
// connection drops with Claude still running: the box is kept, its
// session going (see runClaude). Before the box goes, its branches and
// uncommitted work are fetched here as box/* (the same as onctl agent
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

// providerHint is an onctl command line naming the provider. Always:
// onctl agent has no default provider of its own, so a line without -p
// could land on another provider's boxes.
func providerHint(line string) string {
	return "onctl -p " + cloudProvider + " " + strings.TrimPrefix(line, "onctl ")
}
