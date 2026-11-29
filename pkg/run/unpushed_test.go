package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// An ephemeral --repo box has no checkout here to fetch its work into,
// so it may only go when nothing is left on it alone: each kind of
// unpushed work is named, and pushed work (or none) lets it go. A clone
// that never happened (setup failed first) is skipped.
func TestUnpushed(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	shOut := func(script string) string {
		t.Helper()
		out, err := exec.Command("sh", "-c", script).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	root := t.TempDir()
	origin, seed, dir := filepath.Join(root, "origin.git"), filepath.Join(root, "seed"), filepath.Join(root, "repo")
	runIn(t, root, "git", "init", "-q", "--bare", origin)
	runIn(t, root, "git", "clone", "-q", origin, seed)
	write(t, filepath.Join(seed, "a.txt"), "a")
	runIn(t, seed, "git", "add", "-A")
	runIn(t, seed, "git", "-c", "user.name=u", "-c", "user.email=u@x", "commit", "-qm", "init")
	runIn(t, seed, "git", "push", "-q", "origin", "HEAD")
	runIn(t, root, "sh", "-c", CloneScript(origin, dir, "onctl/b18e00"))
	runIn(t, dir, "git", "config", "user.name", "Box User")
	runIn(t, dir, "git", "config", "user.email", "box@example.com")
	check := UnpushedScript([]string{dir, filepath.Join(root, "never-cloned")})

	if got := shOut(check); got != "" {
		t.Fatalf("fresh clone, nothing done: got %q", got)
	}
	write(t, filepath.Join(dir, "a.txt"), "edited")
	if got := shOut(check); got != dir+": uncommitted changes" {
		t.Fatalf("edited: got %q", got)
	}
	runIn(t, dir, "git", "commit", "-qam", "edit")
	if got := shOut(check); got != dir+": 1 commit(s) on onctl/b18e00 not pushed" {
		t.Fatalf("committed: got %q", got)
	}
	runIn(t, dir, "git", "push", "-q", "origin", "HEAD")
	if got := shOut(check); got != "" {
		t.Fatalf("pushed: got %q", got)
	}
	write(t, filepath.Join(dir, "a.txt"), "stashed")
	runIn(t, dir, "git", "stash", "-q")
	if got := shOut(check); got != dir+": stashed changes" {
		t.Fatalf("stashed: got %q", got)
	}
}
