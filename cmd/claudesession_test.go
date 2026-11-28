package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

func TestWorkspace(t *testing.T) {
	main := boxrun.NewWorkspace("/w/app", "")
	if main.Dir != "/w/app" || main.Session != "claude" || main.GHSocket != boxrun.GitHubSocket {
		t.Errorf("main: %+v", main)
	}
	if workspaceAttachHint(main, "claude-app") != "onctl claude --box claude-app" {
		t.Error(workspaceAttachHint(main, "claude-app"))
	}
	auth := boxrun.NewWorkspace("/w/app", "auth")
	if auth.Dir != "/w/app@auth" || auth.Session != "claude-auth" || auth.GHSocket != "/root/.boxctl/gh-auth.sock" {
		t.Errorf("workspace: %+v", auth)
	}
	if workspaceAttachHint(auth, "claude-app") != "onctl claude --box claude-app --workspace auth" {
		t.Error(workspaceAttachHint(auth, "claude-app"))
	}
	if auth.EnvFile() == main.EnvFile() || !strings.HasPrefix(auth.EnvFile(), "/run/") {
		t.Errorf("env files: %s %s", main.EnvFile(), auth.EnvFile())
	}
}

func TestClaudeEnv(t *testing.T) {
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-fromenv-xxxxxxxxxxxx")
	env, key, err := claudeEnv(claudeAuthAuto)
	if err != nil || key != "" || env != "export CLAUDE_CODE_OAUTH_TOKEN='sk-ant-oat01-fromenv-xxxxxxxxxxxx'\n" {
		t.Fatalf("auto with a token here: %q %q %v", env, key, err)
	}
	if env, _, _ := claudeEnv(claudeAuthLogin); env != "" {
		t.Error("login mode passed a credential")
	}
	t.Setenv("ANTHROPIC_API_KEY", "")
	if _, _, err := claudeEnv(claudeAuthAPIKey); err == nil {
		t.Error("api-key without ANTHROPIC_API_KEY")
	}
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-api03-abcdefghijklmnopqrstuvwxyz")
	env, key, err = claudeEnv(claudeAuthAPIKey)
	if err != nil || key == "" || !strings.HasPrefix(env, "export ANTHROPIC_API_KEY=") {
		t.Fatalf("api-key: %q %v", env, err)
	}
	if _, _, err := claudeEnv("bogus"); err == nil {
		t.Error("unknown mode accepted")
	}
}

func TestResolveWorkspace(t *testing.T) {
	prevWorkspace, prevOwn, prevBox, prevProj := claudeWorkspace, claudeOwnBox, claudeBox, claudeProject
	t.Cleanup(func() {
		claudeWorkspace, claudeOwnBox, claudeBox, claudeProject = prevWorkspace, prevOwn, prevBox, prevProj
	})

	claudeProject = t.TempDir()
	claudeWorkspace, claudeOwnBox, claudeBox = "Bad_Name", false, ""
	if resolveWorkspace() == nil {
		t.Error("an invalid workspace name was accepted")
	}
	claudeWorkspace, claudeOwnBox = "", true
	if resolveWorkspace() == nil {
		t.Error("--own-box without --workspace was accepted")
	}
	claudeWorkspace, claudeOwnBox, claudeBox = "auth", true, ""
	if err := resolveWorkspace(); err != nil {
		t.Fatal(err)
	}
	if claudeWorkspace != "" || !strings.HasSuffix(claudeBox, "-auth") || !strings.HasPrefix(claudeBox, "claude-") {
		t.Errorf("own box: workspace %q box %q", claudeWorkspace, claudeBox)
	}
}

// A worktree is a workspace, named with --workspace (-w). --task is gone
// with no alias: in boxctl it now means a task's description, so an old
// `--task auth` must fail here rather than quietly make a worktree.
func TestWorkspaceFlag(t *testing.T) {
	f := claudeCmd.PersistentFlags().Lookup("workspace")
	if f == nil || f.Shorthand != "w" {
		t.Fatalf("--workspace/-w missing: %+v", f)
	}
	if claudeCmd.PersistentFlags().Lookup("task") != nil || claudeCmd.PersistentFlags().ShorthandLookup("t") != nil {
		t.Error("--task/-t is still a flag of onctl claude")
	}
}

// noSavedClaudeToken makes loadClaudeToken find nothing: no token in the
// environment, an empty HOME, and (on macOS) a Keychain that has no entry
// -- a stand-in security, so the real Keychain is never read.
func noSavedClaudeToken(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	bin := t.TempDir()
	write(t, filepath.Join(bin, "security"), "#!/bin/sh\nexit 44\n")
	if err := os.Chmod(filepath.Join(bin, "security"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	return home
}

// --claude-auth token is a promise the box starts logged in, so with no
// token it must fail here, not drop into /login on the box; auto is
// allowed to fall back to /login (no env, no error).
func TestClaudeEnvWithoutSavedToken(t *testing.T) {
	noSavedClaudeToken(t)
	if env, _, err := claudeEnv(claudeAuthToken); err == nil || env != "" || !strings.Contains(err.Error(), "onctl claude login") {
		t.Errorf("token mode with no token: env %q err %v", env, err)
	}
	if env, key, err := claudeEnv(claudeAuthAuto); err != nil || env != "" || key != "" {
		t.Errorf("auto with no token should fall back to /login: %q %q %v", env, key, err)
	}
}

// The token `onctl claude login` saved (here: its file) is what token
// mode hands the box -- not only one in the environment.
func TestClaudeEnvUsesSavedToken(t *testing.T) {
	noSavedClaudeToken(t)
	p, err := boxrun.ClaudeTokenPath()
	if err != nil {
		t.Fatal(err)
	}
	write(t, p, "sk-ant-oat01-saved\n")
	env, key, err := claudeEnv(claudeAuthToken)
	if err != nil || key != "" || env != "export CLAUDE_CODE_OAUTH_TOKEN='sk-ant-oat01-saved'\n" {
		t.Errorf("token mode with a saved token: %q %q %v", env, key, err)
	}
}

// The env file is sourced by sh on the box, so a key must arrive exactly
// -- trimmed of the newline a pasted export carries, and with shell
// characters inert -- and the key returned for pre-approval must be the
// same one Claude sees, or its suffix won't match and Claude asks again.
func TestClaudeEnvAPIKeyIsSourcedExactly(t *testing.T) {
	raw := "sk-ant-api03-it's$HOME`x`-abcdefghijklmnop"
	t.Setenv("ANTHROPIC_API_KEY", "  "+raw+"\n")
	env, key, err := claudeEnv(claudeAuthAPIKey)
	if err != nil {
		t.Fatal(err)
	}
	if key != raw {
		t.Errorf("returned key %q, want %q", key, raw)
	}
	c := exec.Command("sh", "-c", env+`printf %s "$ANTHROPIC_API_KEY"`)
	c.Env = []string{"PATH=/usr/bin:/bin", "HOME=/nonexistent"}
	out, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != raw {
		t.Errorf("claude would see %q, want %q", out, raw)
	}
	t.Setenv("ANTHROPIC_API_KEY", "   \n")
	if _, _, err := claudeEnv(claudeAuthAPIKey); err == nil {
		t.Error("a whitespace-only ANTHROPIC_API_KEY was accepted")
	}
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
	run(t, proj, "git", "init", "-q", "-b", "main")
	write(t, filepath.Join(proj, "a.txt"), "a")
	run(t, proj, "git", "add", "-A")
	run(t, proj, "git", "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init")

	sh(t, boxrun.WorktreeScript(proj, "auth"))
	if gitOut(t, boxrun.WorkspaceDir(proj, "auth"), "branch", "--show-current") != "auth" {
		t.Fatal("workspace worktree isn't on branch auth")
	}
	sh(t, boxrun.WorktreeScript(proj, "auth")) // again: already there, no error
	// An existing branch is checked out, not recreated.
	run(t, proj, "git", "branch", "billing")
	sh(t, boxrun.WorktreeScript(proj, "billing"))
	if gitOut(t, boxrun.WorkspaceDir(proj, "billing"), "branch", "--show-current") != "billing" {
		t.Fatal("billing worktree")
	}

	ws := parseWorktrees(gitOut(t, proj, "worktree", "list", "--porcelain"), proj)
	var names []string
	for _, w := range ws {
		names = append(names, w.name+"="+w.wipName())
	}
	if want := []string{"=wip", "auth=wip-auth", "billing=wip-billing"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("worktrees %v, want %v", names, want)
	}
	branches := worktreeBranches(gitOut(t, proj, "worktree", "list", "--porcelain"))
	if branches[boxrun.WorkspaceDir(proj, "auth")] != "auth" {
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
	run(t, proj, "git", "init", "-q", "-b", "main")
	write(t, filepath.Join(proj, "a.txt"), "a")
	run(t, proj, "git", "add", "-A")
	run(t, proj, "git", "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "init")

	sh(t, boxrun.WorktreeScript(proj, "auth"))
	if gitOut(t, boxrun.WorkspaceDir(proj, "auth"), "branch", "--show-current") != "auth" {
		t.Fatal("workspace worktree isn't on branch auth")
	}
	if _, err := os.Stat(filepath.Join(root, "my")); !os.IsNotExist(err) {
		t.Error("the path was split at the space")
	}
}
