package run

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// The box as a git remote: Fetch brings the box's
// branches -- pushed to GitHub or not -- and its uncommitted work back as
// box/*, and Push sends local commits there. Plain git
// over the same ssh as everything else, so nothing is copied file by
// file and nothing is synced. See boxctl-vms's
// docs/plans/claude-on-the-box.md ("Getting results back").

// BoxRemote is the name of the git remote for the project's box.
const BoxRemote = "box"

// WipRef is where fetch snapshots the main checkout's uncommitted work, on
// the box, before fetching it as box/wip; a worktree's goes to wipRef-<name>,
// fetched as box/wip-<name>. (Not wip/<name>: git can't have both a ref
// and a directory of refs by one name.)
const WipRef = "refs/boxctl/wip"

// Fetch brings box's branches and uncommitted work here as box/*
// and lists what came -- onctl claude fetch, and what an ephemeral run
// does before deleting its box.
func Fetch(ctx context.Context, box *SSH, dir string, out io.Writer) error {
	// Snapshot the uncommitted work of the main checkout and of every
	// workspace's worktree: box/wip, box/wip-<name>.
	worktrees, err := Worktrees(ctx, box, dir)
	if err != nil {
		return err
	}
	refspecs := []string{"+refs/heads/*:refs/remotes/" + BoxRemote + "/*"}
	var withWip []string
	for _, w := range worktrees {
		snap, err := box.Output(ctx, wipSnapshotScript(w.Dir, w.WipRef()))
		if err != nil {
			return fmt.Errorf("snapshotting the uncommitted work in %s on %s: %w", w.Dir, box.Name, err)
		}
		if strings.TrimSpace(string(snap)) != "none" {
			refspecs = append(refspecs, "+"+w.WipRef()+":refs/remotes/"+BoxRemote+"/"+w.WipName())
			withWip = append(withWip, BoxRemote+"/"+w.WipName())
		}
	}
	// One fetch, so --prune sees each box/wip* as a snapshot's destination
	// and keeps it while there is one -- and drops it, along with branches
	// deleted on the box, once there isn't.
	if err := gitWith(ctx, box, dir, out, append([]string{"fetch", "--prune", BoxRemote}, refspecs...)...); err != nil {
		return err
	}

	refs, err := exec.CommandContext(ctx, "git", "-C", dir, "for-each-ref",
		"--format=%(refname:short)\t%(objectname:short)\t%(subject)", "refs/remotes/"+BoxRemote+"/").Output()
	if err != nil {
		return err
	}
	say(out, "From %s:", box.Name)
	for _, line := range strings.Split(strings.TrimSpace(string(refs)), "\n") {
		if line != "" {
			say(out, "  %s", strings.ReplaceAll(line, "\t", "  "))
		}
	}
	if len(withWip) == 0 {
		say(out, "No uncommitted work on the box.")
	} else {
		say(out, "Uncommitted work on the box: git show --stat %s", strings.Join(withWip, ", "))
	}
	return nil
}

// Push sends refspecs (HEAD when none) to box's checkout of dir, git's
// output to out.
func Push(ctx context.Context, box *SSH, dir string, refspecs []string, out io.Writer) error {
	// Boxes from before boxctl set this when copying a project.
	if err := box.Run(ctx, "git -C "+ShellQuote(dir)+" config receive.denyCurrentBranch updateInstead", nil); err != nil {
		return err
	}
	if len(refspecs) == 0 {
		refspecs = []string{"HEAD"}
	}
	if err := gitWith(ctx, box, dir, out, append([]string{"push", BoxRemote}, refspecs...)...); err != nil {
		return fmt.Errorf("%w (if the box's checked-out branch has uncommitted changes, push to another branch or have Claude commit first)", err)
	}
	return nil
}

// EnsureRemote adds the box remote to dir here, or points it at box.
func EnsureRemote(ctx context.Context, box *SSH, dir string) error {
	want := box.RemoteURL(dir)
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "remote", "get-url", BoxRemote).Output()
	switch {
	case err != nil:
		return exec.CommandContext(ctx, "git", "-C", dir, "remote", "add", BoxRemote, want).Run()
	case strings.TrimSpace(string(out)) != want:
		return exec.CommandContext(ctx, "git", "-C", dir, "remote", "set-url", BoxRemote, want).Run()
	}
	return nil
}

// gitWith runs git in dir here with box's ssh, its output to out.
func gitWith(ctx context.Context, box *SSH, dir string, out io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_SSH_COMMAND="+box.GitSSHCommand())
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}

// Worktree is a workspace: the main checkout ("" name) or a worktree.
type Worktree struct {
	Name, Dir string
}

func (w Worktree) WipRef() string {
	if w.Name == "" {
		return WipRef
	}
	return WipRef + "-" + w.Name
}

func (w Worktree) WipName() string {
	if w.Name == "" {
		return "wip"
	}
	return "wip-" + w.Name
}

// Worktrees lists the project's main checkout and its workspaces' worktrees
// on the box.
func Worktrees(ctx context.Context, box *SSH, project string) ([]Worktree, error) {
	out, err := box.Output(ctx, "git -C "+ShellQuote(project)+" worktree list --porcelain")
	if err != nil {
		return nil, fmt.Errorf("listing worktrees on %s: %w", box.Name, err)
	}
	return ParseWorktrees(string(out), project), nil
}

// ParseWorktrees picks the main checkout and the workspaces out of `git
// worktree list --porcelain`: worktrees at <project>@<name>, the only
// ones onctl makes.
func ParseWorktrees(porcelain, project string) []Worktree {
	worktrees := []Worktree{{Dir: project}}
	for _, line := range strings.Split(porcelain, "\n") {
		path, ok := strings.CutPrefix(line, "worktree ")
		if !ok {
			continue
		}
		name, ok := strings.CutPrefix(path, project+"@")
		if ok && WorkspaceNamePattern.MatchString(name) {
			worktrees = append(worktrees, Worktree{Name: name, Dir: path})
		}
	}
	return worktrees
}

// wipSnapshotScript commits a working tree on the box -- tracked changes
// and untracked files that aren't ignored, as `git add -A` sees them -- to
// ref on top of its HEAD, through a throwaway index so neither the real
// index nor the files change. Prints the commit, or "none" (and drops
// WipRef) when the tree matches HEAD.
func wipSnapshotScript(dir, ref string) string {
	return `set -e
cd ` + ShellQuote(dir) + `
idx=$(mktemp); trap 'rm -f "$idx"' EXIT
real="$(git rev-parse --git-dir)/index"
# Start from the real index (keeps git's stat cache, so add -A is quick),
# or from none: an empty file isn't a valid index.
if [ -f "$real" ]; then cp "$real" "$idx"; else rm -f "$idx"; fi
export GIT_INDEX_FILE="$idx"
git add -A
tree=$(git write-tree)
export GIT_AUTHOR_NAME="${GIT_AUTHOR_NAME:-$(git config user.name || echo ` + CLI.Branch + `)}"
export GIT_AUTHOR_EMAIL="${GIT_AUTHOR_EMAIL:-$(git config user.email || echo ` + CLI.Branch + `@localhost)}"
export GIT_COMMITTER_NAME="$GIT_AUTHOR_NAME" GIT_COMMITTER_EMAIL="$GIT_AUTHOR_EMAIL"
if head=$(git rev-parse -q --verify 'HEAD^{commit}'); then
  if [ "$tree" = "$(git rev-parse 'HEAD^{tree}')" ]; then git update-ref -d ` + ref + ` 2>/dev/null || true; echo none; exit 0; fi
  c=$(git commit-tree "$tree" -p "$head" -m "Uncommitted work on the box")
else
  c=$(git commit-tree "$tree" -m "Uncommitted work on the box")
fi
git update-ref ` + ref + ` "$c"
echo "$c"`
}

// WorktreeBranches maps each worktree's path to its branch, from `git
// worktree list --porcelain`.
func WorktreeBranches(porcelain string) map[string]string {
	branches := map[string]string{}
	path := ""
	for _, line := range strings.Split(porcelain, "\n") {
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			path = p
		} else if b, ok := strings.CutPrefix(line, "branch refs/heads/"); ok {
			branches[path] = b
		}
	}
	return branches
}
