package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// A box's work outlives it too, next to its conversation: what the agent
// hadn't pushed when the box went -- its branches' commits that aren't
// on origin, and its uncommitted changes -- is kept here as a git bundle
// (SaveWork), and a new box gets it back on top of its fresh clone
// (RestoreWork, Options.Work), so the agent finds the tree it left. The
// box's disk itself (installed packages, files outside the clone) is on
// its host and isn't reached from here: the clone is what can be.

// WorkHeadRef is where a bundle records the commit the box had checked
// out, WorkWipRef its uncommitted changes, committed on top of it
// (wipSnapshotScript), and under WorkBranchRefs the branch's name: a ref
// named after it, since a bundle carries refs, not files. A bundle
// leaves out a ref whose commit is on origin already, so the branch's
// ref points at the wip commit when there is one, and the head is its
// parent then.
const (
	WorkHeadRef    = "refs/onctl/work/head"
	WorkWipRef     = "refs/onctl/work/wip"
	WorkBranchRefs = "refs/onctl/work/branch/"
)

// dropWorkRefs is the shell that deletes the refs above in the clone the
// shell is in: before they are set again, and once they are put back.
const dropWorkRefs = `git for-each-ref --format='delete %(refname)' refs/onctl/work/ | git update-ref --stdin`

// workBundle is the bundle kept in dir for the clone at repoDir.
func workBundle(dir, repoDir string) string {
	return filepath.Join(dir, path.Base(repoDir)+".bundle")
}

// saveWorkScript writes the clone at dir's work to stdout as a git
// bundle -- its branches, HEAD as WorkHeadRef with its branch's name
// under WorkBranchRefs, and the uncommitted changes as WorkWipRef --
// less what is on origin already; nothing when everything is pushed. A
// directory that isn't a clone writes nothing: a setup that failed before
// the clone has no work.
func saveWorkScript(dir string) string {
	d := ShellQuote(dir)
	return `[ -d ` + d + `/.git ] || exit 0
cd ` + d + ` || exit 1
` + dropWorkRefs + `
( ` + wipSnapshotScript(dir, WorkWipRef) + ` ) >/dev/null || exit 1
head=$(git rev-parse -q --verify 'HEAD^{commit}') || exit 0
git update-ref ` + WorkHeadRef + ` "$head"
top=$(git rev-parse -q --verify ` + WorkWipRef + ` || echo "$head")
if branch=$(git symbolic-ref -q --short HEAD); then git update-ref ` + WorkBranchRefs + `"$branch" "$top"; fi
refs=$(git for-each-ref --format='%(refname)' refs/heads refs/onctl/work/)
[ -n "$(git rev-list $refs --not --remotes=origin | head -n1)" ] || exit 0
git bundle create - $refs --not --remotes=origin`
}

// SaveWork keeps the work in the clones at repoDirs on box in dir, a
// bundle each, in place of what was kept before. A clone with nothing
// that isn't pushed leaves no bundle: what was kept from an earlier turn
// is pushed by now, so putting it back would undo the push. A copy that
// fails keeps the bundle from before.
func SaveWork(ctx context.Context, box *SSH, dir string, repoDirs []string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, repoDir := range repoDirs {
		var buf bytes.Buffer
		if err := box.StreamTo(ctx, saveWorkScript(repoDir), &buf); err != nil {
			return fmt.Errorf("saving %s's work in %s: %w", box.Name, repoDir, err)
		}
		bundle := workBundle(dir, repoDir)
		if buf.Len() == 0 {
			if err := os.Remove(bundle); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		tmp := bundle + ".saving"
		if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
			return err
		}
		if err := os.Rename(tmp, bundle); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	return nil
}

// HasWork says whether dir holds work saved from a box (SaveWork).
func HasWork(dir string) bool {
	matches, _ := filepath.Glob(filepath.Join(dir, "*.bundle"))
	return len(matches) > 0
}

// restoreWorkScript puts the bundle on stdin back on the clone at dir, a
// fresh one: its branches are made as they were, the box's checked out
// again by its name, and the uncommitted changes are uncommitted again
// on top of it, the working tree as the box had it. The bundle is
// checked before anything is touched: it leaves out what the old box had
// of origin, so the clone has to have that (Session.restoreWork fetches
// it first). Prints the branch.
func restoreWorkScript(dir string) string {
	d := ShellQuote(dir)
	return `set -e
cd ` + d + `
b=$(mktemp); trap 'rm -f "$b" "$b.err"' EXIT
cat >"$b"
git bundle verify -q "$b" >/dev/null 2>"$b.err" || { cat "$b.err" >&2; exit 1; }
git fetch -q "$b" '+refs/heads/*:refs/heads/*' '+refs/onctl/work/*:refs/onctl/work/*'
branch=$(git for-each-ref --format='%(refname:lstrip=4)' ` + WorkBranchRefs + ` | head -n1)
head=$(git rev-parse -q --verify ` + WorkHeadRef + ` || git rev-parse ` + WorkWipRef + `^)
if [ -n "$branch" ]; then
  git checkout -q -B "$branch" "$head"
else
  git checkout -q --detach "$head"
fi
if git rev-parse -q --verify ` + WorkWipRef + ` >/dev/null; then
  git read-tree -u --reset ` + WorkWipRef + `
  git reset -q "$head"
fi
` + dropWorkRefs + `
echo "$branch"`
}

// RestoreWork puts the work kept in dir (SaveWork) back on box, in the
// clones at repoDirs that have a bundle there, and says what it did to
// progress. A clone whose bundle can't be put back is left as cloned,
// and that is the error: the run goes on without it.
func RestoreWork(ctx context.Context, box *SSH, dir string, repoDirs []string, progress io.Writer) error {
	var errs []error
	for _, repoDir := range repoDirs {
		bundle := workBundle(dir, repoDir)
		f, err := os.Open(bundle)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out, err := box.OutputWith(ctx, restoreWorkScript(repoDir), f)
		_ = f.Close()
		if err != nil {
			errs = append(errs, fmt.Errorf("putting the work kept in %s back in %s on %s: %w", bundle, repoDir, box.Name, err))
			continue
		}
		if branch := strings.TrimSpace(string(out)); branch != "" {
			say(progress, "Put the work the last box had in %s back, on branch %s.", repoDir, branch)
		} else {
			say(progress, "Put the work the last box had in %s back.", repoDir)
		}
	}
	return errors.Join(errs...)
}

// restoreWork puts Options.Work back on the clones at dirs, once origin
// is fetched into each that has a bundle, with the run's GitHub
// credentials as the clone was: a clone of one branch lacks the commits
// the agent had pushed on its own, which the bundle leaves out. A fetch
// that fails is left to the restore to say: the bundle's check tells.
func (s *Session) restoreWork(ctx context.Context, dirs []string) error {
	for _, dir := range dirs {
		if _, err := os.Stat(workBundle(s.o.Work, dir)); err != nil {
			continue
		}
		_ = s.runWithGitHub(ctx, "GIT_TERMINAL_PROMPT=0 git -C "+ShellQuote(dir)+" fetch -q origin")
	}
	return RestoreWork(ctx, s.Box, s.o.Work, dirs, s.o.Progress)
}
