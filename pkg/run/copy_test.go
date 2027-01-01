package run

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// runIn runs the command line args in dir, failing the test on error.
func runIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
}

func write(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestProjectFilesFollowsGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	// Only the repository's own rules: a global excludesFile (most Macs
	// ignore .DS_Store there) would change what git lists.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	runIn(t, dir, "git", "init", "-q")
	write(t, filepath.Join(dir, ".gitignore"), "node_modules/\n*.log\n")
	write(t, filepath.Join(dir, "a.txt"), "a")
	write(t, filepath.Join(dir, "gone.txt"), "x")
	runIn(t, dir, "git", "add", "-A")
	runIn(t, dir, "git", "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init")
	write(t, filepath.Join(dir, "new/b.txt"), "b")                    // untracked
	write(t, filepath.Join(dir, "node_modules/x.js"), "x")            // ignored
	write(t, filepath.Join(dir, "debug.log"), "x")                    // ignored
	write(t, filepath.Join(dir, ".DS_Store"), "x")                    // untracked, but Finder's
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil { // deleted, not staged
		t.Fatal(err)
	}

	files, err := projectFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	var work []string
	hasGit := false
	for _, f := range files {
		if strings.HasPrefix(f, ".git/") {
			hasGit = true
			continue
		}
		work = append(work, f)
	}
	want := []string{".DS_Store", ".gitignore", "a.txt", "new/b.txt"}
	if !reflect.DeepEqual(work, want) {
		t.Errorf("working-tree files %v, want %v", work, want)
	}
	if !hasGit {
		t.Error(".git wasn't included")
	}
}

func TestProjectFilesOutsideGit(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a/b.txt"), "b")
	write(t, filepath.Join(dir, ".DS_Store"), "x")
	files, err := projectFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(files, []string{"a/b.txt"}) {
		t.Fatalf("got %v", files)
	}
}

func TestAddFilesKeepsModesAndLinks(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "run.sh"), "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(dir, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("run.sh", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := AddFiles(tw, dir, []string{"link", "missing", "run.sh"}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(&buf)
	got := map[string]*tar.Header{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got[h.Name] = h
	}
	if len(got) != 2 {
		t.Fatalf("entries %v: a file gone since listing must be skipped", got)
	}
	if h := got["run.sh"]; h.Mode&0o111 == 0 || h.Uname != "root" || h.Uid != 0 {
		t.Errorf("run.sh: %+v", h)
	}
	if h := got["link"]; h.Typeflag != tar.TypeSymlink || h.Linkname != "run.sh" {
		t.Errorf("link: %+v", h)
	}
}

func TestBoxSettingsDropsMachineSpecificKeys(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	write(t, p, `{"model":"opus","permissions":{"allow":["Bash(ls)"]},"hooks":{"Stop":[]},"statusLine":{"command":"~/bin/x"},"env":{"SECRET":"1"},"enabledPlugins":{"x@y":true}}`)
	data, err := boxSettings(p)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	// model, permissions, the box's hooks and its skipped confirmation.
	if len(got) != 4 || got["model"] != "opus" || got["permissions"] == nil {
		t.Fatalf("got %v", got)
	}
	// Your hooks run programs on this machine; the box's say what its
	// Claude is doing, for the Board.
	if !reflect.DeepEqual(statusHooks(t, data), statusHooks(t, mustJSON(t, map[string]json.RawMessage{"hooks": ClaudeStatusHooks()}))) {
		t.Fatalf("hooks: %s", data)
	}
	// Sessions run with permissions off; without this Claude would stop
	// at a confirmation whose default is "No, exit".
	var skip struct {
		Skip bool `json:"skipDangerousModePermissionPrompt"`
	}
	if err := json.Unmarshal(data, &skip); err != nil || !skip.Skip {
		t.Fatalf("the confirmation isn't skipped: %s", data)
	}
	// With no settings.json, the box's Claude still says what it is doing.
	data, err = boxSettings(filepath.Join(t.TempDir(), "none.json"))
	if err != nil || len(statusHooks(t, data)) == 0 {
		t.Fatalf("missing settings.json: %s %v", data, err)
	}
}

func statusHooks(t *testing.T, settings []byte) map[string]any {
	t.Helper()
	var v struct {
		Hooks map[string]any `json:"hooks"`
	}
	if err := json.Unmarshal(settings, &v); err != nil {
		t.Fatal(err)
	}
	return v.Hooks
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestCloneURL: a GitHub origin of any shape is cloned over https (the
// box's credential helper serves that); another origin as it is; no
// origin means the project is copied, not cloned.
func TestCloneURL(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repo := func(origin string) string {
		dir := t.TempDir()
		runIn(t, dir, "git", "init", "-q")
		if origin != "" {
			runIn(t, dir, "git", "remote", "add", "origin", origin)
		}
		return dir
	}
	for origin, want := range map[string]string{
		"git@github.com:acme/api.git":         "https://github.com/acme/api.git",
		"ssh://git@github.com/acme/api":       "https://github.com/acme/api.git",
		"https://github.com/acme/api.git":     "https://github.com/acme/api.git",
		"git@gitlab.example.com:acme/api.git": "git@gitlab.example.com:acme/api.git",
		"":                                    "",
	} {
		if got := CloneURL(repo(origin)); got != want {
			t.Errorf("CloneURL(origin %q) = %q, want %q", origin, got, want)
		}
	}
	if got := CloneURL(t.TempDir()); got != "" {
		t.Errorf("CloneURL(not a repository) = %q", got)
	}
}

func TestClaudeProjectKey(t *testing.T) {
	for dir, want := range map[string]string{
		"/Users/cd/cdalar/boxctl-vms":                  "-Users-cd-cdalar-boxctl-vms",
		"/Users/cd/.herdr/worktrees/boxctl-vms/wt-1a2": "-Users-cd--herdr-worktrees-boxctl-vms-wt-1a2",
		"/home/me/my_proj v2":                          "-home-me-my-proj-v2",
	} {
		if got := claudeProjectKey(dir); got != want {
			t.Errorf("claudeProjectKey(%q) = %q, want %q", dir, got, want)
		}
	}
}

func TestFindTranscript(t *testing.T) {
	projects := t.TempDir()
	id := "e62ceefd-b2d9-4e12-8261-b114765d7977"
	write(t, filepath.Join(projects, "-Users-me-app", id+".jsonl"), "{}\n")
	write(t, filepath.Join(projects, "-Users-me-app-sub", "other.jsonl"), "{}\n")
	got, err := FindTranscript(projects, id)
	if err != nil || got != filepath.Join(projects, "-Users-me-app", id+".jsonl") {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := FindTranscript(projects, "11111111-2222-3333-4444-555555555555"); err == nil {
		t.Error("found a session that doesn't exist")
	}
	for _, bad := range []string{"", "../../etc/passwd", "*", "a/b", "short"} {
		if _, err := FindTranscript(projects, bad); err == nil || !strings.Contains(err.Error(), "isn't a Claude Code session ID") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestGitHubRepo(t *testing.T) {
	dir := t.TempDir()
	runIn(t, dir, "git", "init", "-q")
	if GitHubRepo(dir) != "" {
		t.Error("no origin should give no repo")
	}
	runIn(t, dir, "git", "remote", "add", "origin", "https://example.com/placeholder")
	for url, want := range map[string]string{
		"git@github.com:cdalar/boxctl.git":       "cdalar/boxctl",
		"https://github.com/cdalar/boxctl":       "cdalar/boxctl",
		"ssh://git@github.com/cdalar/boxctl.git": "cdalar/boxctl",
		"https://gitlab.com/x/y.git":             "",
	} {
		runIn(t, dir, "git", "remote", "remove", "origin")
		runIn(t, dir, "git", "remote", "add", "origin", url)
		if got := GitHubRepo(dir); got != want {
			t.Errorf("%s: got %q, want %q", url, got, want)
		}
	}
}

// TestCloneScript runs the box-side script for real against a local
// repository: the default branch comes down, every branch is mapped for
// later fetches, and Claude starts on a branch of its own.
func TestCloneScript(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	origin := filepath.Join(t.TempDir(), "origin")
	runIn(t, t.TempDir(), "git", "init", "-q", "-b", "main", origin)
	write(t, filepath.Join(origin, "README"), "hi\n")
	runIn(t, origin, "git", "-c", "user.name=t", "-c", "user.email=t@x", "add", ".")
	runIn(t, origin, "git", "-c", "user.name=t", "-c", "user.email=t@x", "commit", "-q", "-m", "init")
	runIn(t, origin, "git", "branch", "other")

	dir := filepath.Join(t.TempDir(), "work", "onctl")
	c := exec.Command("sh", "-c", CloneScript(origin, dir, "onctl/ab12cd"))
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("clone script: %v\n%s", err, out)
	}
	branch, _ := exec.Command("git", "-C", dir, "branch", "--show-current").Output()
	if strings.TrimSpace(string(branch)) != "onctl/ab12cd" {
		t.Errorf("on branch %q", branch)
	}
	if _, err := os.Stat(filepath.Join(dir, "README")); err != nil {
		t.Errorf("README missing: %v", err)
	}
	// --single-branch fetched main only, but a later fetch sees other.
	runIn(t, dir, "git", "fetch", "-q", "origin")
	refs, _ := exec.Command("git", "-C", dir, "branch", "-r").Output()
	if !strings.Contains(string(refs), "origin/other") {
		t.Errorf("remote branches after fetch: %q", refs)
	}
	// A second clone into the same place would clone into the checkout.
	if out, err := exec.Command("sh", "-c", CloneScript(origin, dir, "onctl/ef34ab")).CombinedOutput(); err == nil || !strings.Contains(string(out), "already exists") {
		t.Errorf("cloning over an existing directory: %v, %s", err, out)
	}
}

// A pull request's branch is cloned as it is, its commits and all, with
// the default branch there to merge and plain git push going back to it;
// a second clone into the same place is refused, not merged into.
func TestCloneBranchScript(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	root := t.TempDir()
	origin := filepath.Join(root, "origin")
	git := []string{"git", "-c", "user.name=t", "-c", "user.email=t@t"}
	runIn(t, root, "git", "init", "-q", "-b", "main", origin)
	write(t, filepath.Join(origin, "a.txt"), "a")
	runIn(t, origin, append(git, "add", ".")...)
	runIn(t, origin, append(git, "commit", "-q", "-m", "init")...)
	runIn(t, origin, "git", "checkout", "-q", "-b", "fix/x")
	write(t, filepath.Join(origin, "b.txt"), "b")
	runIn(t, origin, append(git, "add", ".")...)
	runIn(t, origin, append(git, "commit", "-q", "-m", "fix")...)

	dir := filepath.Join(root, "box", "n")
	script := CloneBranchScript(origin, dir, "fix/x")
	if out, err := exec.Command("sh", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	rev := func(arg string) string {
		out, err := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", arg).Output()
		if err != nil {
			t.Fatalf("rev-parse %s: %v", arg, err)
		}
		return strings.TrimSpace(string(out))
	}
	if head := rev("HEAD"); head != "fix/x" {
		t.Errorf("HEAD = %q", head)
	}
	if err := exec.Command("git", "-C", dir, "rev-parse", "--verify", "-q", "origin/main").Run(); err != nil {
		t.Errorf("origin/main wasn't fetched: %v", err)
	}
	if up := rev("@{u}"); up != "origin/fix/x" {
		t.Errorf("upstream = %q", up)
	}
	if _, err := os.Stat(filepath.Join(dir, "b.txt")); err != nil {
		t.Errorf("the pull request's commit isn't there: %v", err)
	}
	if out, err := exec.Command("sh", "-c", script).CombinedOutput(); err == nil || !strings.Contains(string(out), "already exists") {
		t.Errorf("second clone: %v %s", err, out)
	}
}
