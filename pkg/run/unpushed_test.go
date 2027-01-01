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

// A done task's box is deleted at once only when the box says nothing
// on it is only there (Run.Pushed), so the count must be 0 for work that
// is all pushed and for nothing else: not for an edit, a commit, a
// project that is no clone at all (its files are nowhere else), nor a
// clone inside a project of several.
func TestUnpushedCount(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	count := func(dir string) string {
		t.Helper()
		out, err := exec.Command("sh", "-c", "d="+ShellQuote(dir)+"; "+unpushedLine).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		// The line as the status script has it, so what the shell makes
		// of it there is what is tested.
		return strings.TrimPrefix(strings.TrimSpace(string(out)), "unpushed=")
	}
	root := t.TempDir()
	origin, seed := filepath.Join(root, "origin.git"), filepath.Join(root, "seed")
	project := filepath.Join(root, "project")
	dir := filepath.Join(project, "repo")
	runIn(t, root, "git", "init", "-q", "--bare", origin)
	runIn(t, root, "git", "clone", "-q", origin, seed)
	write(t, filepath.Join(seed, "a.txt"), "a")
	runIn(t, seed, "git", "add", "-A")
	runIn(t, seed, "git", "-c", "user.name=u", "-c", "user.email=u@x", "commit", "-qm", "init")
	runIn(t, seed, "git", "push", "-q", "origin", "HEAD")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := count(project); got != "1" {
		t.Fatalf("a project with no clone: got %q", got)
	}
	runIn(t, root, "sh", "-c", CloneScript(origin, dir, "onctl/b18e00"))
	runIn(t, dir, "git", "config", "user.name", "Box User")
	runIn(t, dir, "git", "config", "user.email", "box@example.com")

	if got := count(dir); got != "0" {
		t.Fatalf("fresh clone: got %q", got)
	}
	if got := count(project); got != "0" {
		t.Fatalf("a project of clones, nothing done: got %q", got)
	}
	write(t, filepath.Join(dir, "a.txt"), "edited")
	if got := count(dir); got != "1" {
		t.Fatalf("edited: got %q", got)
	}
	if got := count(project); got != "1" {
		t.Fatalf("edited, seen from the project: got %q", got)
	}
	runIn(t, dir, "git", "commit", "-qam", "edit")
	if got := count(dir); got != "1" {
		t.Fatalf("committed: got %q", got)
	}
	runIn(t, dir, "git", "push", "-q", "origin", "HEAD")
	if got := count(dir); got != "0" {
		t.Fatalf("pushed: got %q", got)
	}
}

// The box's answer is read as pushed only when it says 0: one that says
// nothing of it (git missing, an older script) keeps its work's benefit
// of the doubt.
func TestParseStatusPushed(t *testing.T) {
	for out, want := range map[string]bool{
		"dir=/root/r\nmux=tmux\nunpushed=0": true,
		"dir=/root/r\nmux=tmux\nunpushed=2": false,
		"dir=/root/r\nmux=tmux\nunpushed=":  false,
		"dir=/root/r\nmux=tmux":             false,
	} {
		s, ok := ParseStatus("b", out)
		if !ok || s.Pushed != want {
			t.Errorf("%q: Pushed = %v, want %v", out, s.Pushed, want)
		}
	}
}
