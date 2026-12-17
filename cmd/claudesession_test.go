package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	boxrun "github.com/cdalar/onctl/pkg/run"
)

func TestWorkspace(t *testing.T) {
	main := boxrun.NewWorkspace("/w/app", "")
	if main.Dir != "/w/app" || main.Session != "claude" || main.GHSocket != boxrun.GitHubSocket {
		t.Errorf("main: %+v", main)
	}
	if workspaceAttachHint(main, "claude-app") != "onctl agent --box claude-app" {
		t.Error(workspaceAttachHint(main, "claude-app"))
	}
	auth := boxrun.NewWorkspace("/w/app", "auth")
	if auth.Dir != "/w/app@auth" || auth.Session != "claude-auth" || auth.GHSocket != "/root/.boxctl/gh-auth.sock" {
		t.Errorf("workspace: %+v", auth)
	}
	if workspaceAttachHint(auth, "claude-app") != "onctl agent --box claude-app --workspace auth" {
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
	prevWorkspace, prevOwn, prevBox, prevProj := claudeWorkspace, claudeOwnBox, claudeBox, claudeDir
	t.Cleanup(func() {
		claudeWorkspace, claudeOwnBox, claudeBox, claudeDir = prevWorkspace, prevOwn, prevBox, prevProj
	})

	claudeDir = t.TempDir()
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
		t.Error("--task/-t is still a flag of onctl agent")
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
	t.Setenv("ANTHROPIC_API_KEY", "")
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
	if env, _, err := claudeEnv(claudeAuthToken); err == nil || env != "" || !strings.Contains(err.Error(), "onctl agent login") {
		t.Errorf("token mode with no token: env %q err %v", env, err)
	}
	if env, key, err := claudeEnv(claudeAuthAuto); err != nil || env != "" || key != "" {
		t.Errorf("auto with no token should fall back to /login: %q %q %v", env, key, err)
	}
}

// With no Claude token here, auto takes this terminal's ANTHROPIC_API_KEY
// rather than leaving the box at /login, which nobody may be there to do
// (a session the Board starts without you); token mode still refuses, as
// it promises a subscription token. A token here wins over the key.
func TestClaudeEnvAutoFallsBackToAPIKey(t *testing.T) {
	noSavedClaudeToken(t)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-api03-terminal-abcdefghijkl")
	env, key, err := claudeEnv(claudeAuthAuto)
	if err != nil || key != "sk-ant-api03-terminal-abcdefghijkl" || !strings.HasPrefix(env, "export ANTHROPIC_API_KEY=") {
		t.Errorf("auto with only a key here: %q %q %v", env, key, err)
	}
	if _, _, err := claudeEnv(claudeAuthToken); err == nil {
		t.Error("token mode took the API key")
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-terminal")
	if env, key, _ := claudeEnv(claudeAuthAuto); key != "" || !strings.HasPrefix(env, "export CLAUDE_CODE_OAUTH_TOKEN=") {
		t.Errorf("a token here comes first: %q %q", env, key)
	}
}

// The token `onctl agent login` saved (here: its file) is what token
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
