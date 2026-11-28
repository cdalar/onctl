package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func sh(t *testing.T, script string) string {
	t.Helper()
	out, err := exec.Command("sh", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// TestWipSnapshot runs the box-side script for real, in a local repo.
func TestWipSnapshot(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	dir := t.TempDir()
	runIn(t, dir, "git", "init", "-q")
	runIn(t, dir, "git", "config", "user.name", "Box User")
	runIn(t, dir, "git", "config", "user.email", "box@example.com")
	write(t, filepath.Join(dir, ".gitignore"), "build/\n")
	write(t, filepath.Join(dir, "a.txt"), "a")
	runIn(t, dir, "git", "add", "-A")
	runIn(t, dir, "git", "commit", "-qm", "init")
	head := gitOut(t, dir, "rev-parse", "HEAD")

	// Clean: nothing to snapshot.
	if got := sh(t, wipSnapshotScript(dir, WipRef)); got != "none" {
		t.Fatalf("clean tree: got %q", got)
	}

	write(t, filepath.Join(dir, "a.txt"), "a, edited")
	write(t, filepath.Join(dir, "new.txt"), "new")
	write(t, filepath.Join(dir, "build/out.bin"), "ignored")
	runIn(t, dir, "git", "add", "a.txt") // a staged change, to check the real index survives
	indexBefore, _ := os.ReadFile(filepath.Join(dir, ".git", "index"))

	c := sh(t, wipSnapshotScript(dir, WipRef))
	if gitOut(t, dir, "rev-parse", WipRef) != c {
		t.Fatalf("%s doesn't point at %s", WipRef, c)
	}
	if parent := gitOut(t, dir, "rev-parse", c+"^"); parent != head {
		t.Errorf("wip parent %s, want HEAD %s", parent, head)
	}
	files := gitOut(t, dir, "ls-tree", "-r", "--name-only", c)
	if !strings.Contains(files, "new.txt") || strings.Contains(files, "build/") {
		t.Errorf("wip tree: %q (want untracked new.txt, not ignored build/)", files)
	}
	if got := gitOut(t, dir, "show", c+":a.txt"); got != "a, edited" {
		t.Errorf("wip a.txt = %q", got)
	}
	if author := gitOut(t, dir, "log", "-1", "--format=%an <%ae>", c); author != "Box User <box@example.com>" {
		t.Errorf("author %q", author)
	}
	// Nothing on the box changes: same index, same HEAD, same status.
	indexAfter, _ := os.ReadFile(filepath.Join(dir, ".git", "index"))
	if string(indexBefore) != string(indexAfter) {
		t.Error("the real index changed")
	}
	if gitOut(t, dir, "rev-parse", "HEAD") != head {
		t.Error("HEAD moved")
	}
	if st := gitOut(t, dir, "status", "--porcelain"); !strings.Contains(st, "M  a.txt") || !strings.Contains(st, "?? new.txt") {
		t.Errorf("status changed: %q", st)
	}

	// Committing everything makes the snapshot go away again.
	runIn(t, dir, "git", "add", "-A")
	runIn(t, dir, "git", "commit", "-qm", "more")
	if got := sh(t, wipSnapshotScript(dir, WipRef)); got != "none" {
		t.Fatalf("after commit: %q", got)
	}
	if exec.Command("git", "-C", dir, "rev-parse", "-q", "--verify", WipRef).Run() == nil {
		t.Errorf("%s survived a clean tree", WipRef)
	}
}

func TestWipSnapshotWithoutCommits(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	dir := t.TempDir()
	runIn(t, dir, "git", "init", "-q")
	write(t, filepath.Join(dir, "first.txt"), "x")
	c := sh(t, wipSnapshotScript(dir, WipRef))
	if n := gitOut(t, dir, "rev-list", "--count", c); n != "1" {
		t.Fatalf("got %s commits", n)
	}
	if a := gitOut(t, dir, "log", "-1", "--format=%an", c); a != "onctl" {
		t.Errorf("no identity: author %q, want onctl", a)
	}
}

// Each workspace's WIP lives under its own ref so pushes from parallel workspaces
// don't clobber each other; the main checkout keeps the bare ref.
func TestBoxWorktreeWipRef(t *testing.T) {
	main := Worktree{}
	assert.Equal(t, WipRef, main.WipRef())
	assert.Equal(t, "wip", main.WipName())

	w := Worktree{Name: "fix-ci"}
	assert.Equal(t, WipRef+"-fix-ci", w.WipRef())
	assert.Equal(t, "wip-fix-ci", w.WipName())
}

func TestWorktreeScript(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	// git reports real paths; macOS's temp dir is behind a symlink.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(root, "app")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	runIn(t, proj, "git", "init", "-q", "-b", "main")
	write(t, filepath.Join(proj, "a.txt"), "a")
	runIn(t, proj, "git", "add", "-A")
	runIn(t, proj, "git", "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init")

	sh(t, WorktreeScript(proj, "auth"))
	if gitOut(t, WorkspaceDir(proj, "auth"), "branch", "--show-current") != "auth" {
		t.Fatal("workspace worktree isn't on branch auth")
	}
	sh(t, WorktreeScript(proj, "auth")) // again: already there, no error
	// An existing branch is checked out, not recreated.
	runIn(t, proj, "git", "branch", "billing")
	sh(t, WorktreeScript(proj, "billing"))
	if gitOut(t, WorkspaceDir(proj, "billing"), "branch", "--show-current") != "billing" {
		t.Fatal("billing worktree")
	}

	ws := ParseWorktrees(gitOut(t, proj, "worktree", "list", "--porcelain"), proj)
	var names []string
	for _, w := range ws {
		names = append(names, w.Name+"="+w.WipName())
	}
	if want := []string{"=wip", "auth=wip-auth", "billing=wip-billing"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("worktrees %v, want %v", names, want)
	}
	branches := WorktreeBranches(gitOut(t, proj, "worktree", "list", "--porcelain"))
	if branches[WorkspaceDir(proj, "auth")] != "auth" {
		t.Errorf("branches %v", branches)
	}
}

// Project paths come from the local machine, where spaces are common;
// the script must quote them everywhere or git gets split arguments.
func TestWorktreeScriptProjectWithSpace(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(root, "my app")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	runIn(t, proj, "git", "init", "-q", "-b", "main")
	write(t, filepath.Join(proj, "a.txt"), "a")
	runIn(t, proj, "git", "add", "-A")
	runIn(t, proj, "git", "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init")

	sh(t, WorktreeScript(proj, "auth"))
	if gitOut(t, WorkspaceDir(proj, "auth"), "branch", "--show-current") != "auth" {
		t.Fatal("workspace worktree isn't on branch auth")
	}
	if _, err := os.Stat(filepath.Join(root, "my")); !os.IsNotExist(err) {
		t.Error("the path was split at the space")
	}
}
