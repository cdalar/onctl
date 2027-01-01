package run

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSessionCommandTakesItsSecrets runs a session's command for real: it
// must source the staged env file, delete it, point the GitHub helpers at
// its socket, and run claude with the token in its environment -- never
// in its arguments.
func TestSessionCommandTakesItsSecrets(t *testing.T) {
	root := t.TempDir()
	s := NewWorkspace("/w/app", "auth")
	s.Ephemeral = true // no shell after: just what claude sees
	envFile := filepath.Join(root, "claude-auth.env")
	line := strings.ReplaceAll(s.CommandLine(Claude, "", nil), ShellQuote(s.EnvFile()), ShellQuote(envFile))
	write(t, envFile, "export CLAUDE_CODE_OAUTH_TOKEN="+ShellQuote("sk-ant-oat01-secret")+"\n")

	bin := t.TempDir()
	write(t, filepath.Join(bin, "claude"), `#!/bin/sh
echo "token=$CLAUDE_CODE_OAUTH_TOKEN socket=$BOXCTL_GH_SOCKET args=$*"
`)
	if err := os.Chmod(filepath.Join(bin, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := exec.Command("sh", "-c", line)
	c.Env = []string{"HOME=" + root, "PATH=" + bin + ":/usr/bin:/bin"}
	out, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != "token=sk-ant-oat01-secret socket=/root/.boxctl/gh-auth.sock args=--dangerously-skip-permissions" {
		t.Errorf("claude saw %q", got)
	}
	if _, err := os.Stat(envFile); !os.IsNotExist(err) {
		t.Error("the env file outlived the start")
	}
	if strings.Contains(line, "sk-ant") {
		t.Error("the token is on the command line")
	}
	// Restarting without a staged file is fine: no secrets, no error.
	if err := exec.Command("sh", "-c", line).Run(); err != nil {
		t.Logf("(claude itself missing on a plain PATH is fine): %v", err)
	}
}

func TestClaudeStateScript(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("no jq")
	}
	home := t.TempDir()
	write(t, filepath.Join(home, ".claude.json"), `{"numStartups":3,"projects":{"/other":{"x":1}}}`)
	script := StateScript([]string{"/w/app", "/w/app@auth"}, "dark", "sk-ant-api03-abcdefghijklmnopqrstuvwxyz")
	c := exec.Command("sh", "-c", script)
	c.Env = append(os.Environ(), "HOME="+home)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	projects := got["projects"].(map[string]any)
	approved := got["customApiKeyResponses"].(map[string]any)["approved"].([]any)
	if got["hasCompletedOnboarding"] != true || got["theme"] != "dark" || got["numStartups"] != float64(3) ||
		projects["/w/app"].(map[string]any)["hasTrustDialogAccepted"] != true ||
		projects["/w/app@auth"].(map[string]any)["hasTrustDialogAccepted"] != true ||
		projects["/other"] == nil ||
		!reflect.DeepEqual(approved, []any{"defghijklmnopqrstuvwxyz"[3:]}) && !reflect.DeepEqual(approved, []any{apiKeySuffix("sk-ant-api03-abcdefghijklmnopqrstuvwxyz")}) {
		t.Fatalf("got %s", data)
	}
	if strings.Contains(string(data), "sk-ant-api03") {
		t.Error("the API key itself was stored")
	}
}

// Claude Code files an approved key under its last 20 characters; any
// other length and the approval never matches.
func TestAPIKeySuffix(t *testing.T) {
	long := "sk-ant-api03-" + strings.Repeat("x", 10) + "ABCDEFGHIJKLMNOPQRST"
	for in, want := range map[string]string{
		long:                   "ABCDEFGHIJKLMNOPQRST",
		"ABCDEFGHIJKLMNOPQRST": "ABCDEFGHIJKLMNOPQRST",
		"short":                "short",
		"":                     "",
	} {
		if got := apiKeySuffix(in); got != want {
			t.Errorf("apiKeySuffix(%q) = %q, want %q", in, got, want)
		}
	}
}

// fakeSSH puts an ssh on PATH that logs its arguments and runs the remote
// command locally with sh, stdin passed through.
func fakeSSH(t *testing.T) (argsLog string) {
	t.Helper()
	bin := t.TempDir()
	argsLog = filepath.Join(t.TempDir(), "ssh-args")
	write(t, filepath.Join(bin, "ssh"), `#!/bin/sh
printf '%s\n' "$@" >>`+ShellQuote(argsLog)+`
for a; do last=$a; done
exec sh -c "$last"
`)
	if err := os.Chmod(filepath.Join(bin, "ssh"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	return argsLog
}

// stageClaudeEnv must land the secrets exactly where the session's
// command reads them, readable by root alone, and send them over stdin:
// on ssh's command line any user on either machine could read them in ps.
func TestStageClaudeEnv(t *testing.T) {
	argsLog := fakeSSH(t)
	_, runDir := boxPaths(t)
	box := NewSSH("b", "root@b")
	s := NewWorkspace("/w/app", "auth")
	env := "export CLAUDE_CODE_OAUTH_TOKEN='sk-ant-oat01-secret'\n"

	if err := StageEnv(context.Background(), box, s, env); err != nil {
		t.Fatal(err)
	}
	if s.EnvFile() != filepath.Join(runDir, "claude-auth.env") {
		t.Fatalf("env file %s is not in the run dir %s", s.EnvFile(), runDir)
	}
	got, err := os.ReadFile(s.EnvFile())
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != env {
		t.Errorf("staged %q, want %q", got, env)
	}
	fi, err := os.Stat(s.EnvFile())
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("env file mode %v, want 0600", fi.Mode().Perm())
	}
	if args, _ := os.ReadFile(argsLog); strings.Contains(string(args), "sk-ant") {
		t.Errorf("the secret is on ssh's command line: %s", args)
	}

	// Login mode has nothing to stage: no file, and no round trip to the box.
	if err := os.Remove(argsLog); err != nil {
		t.Fatal(err)
	}
	main := NewWorkspace("/w/app", "")
	if err := StageEnv(context.Background(), box, main, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(argsLog); !os.IsNotExist(err) {
		t.Error("an empty env still ran ssh")
	}
	if _, err := os.Stat(main.EnvFile()); !os.IsNotExist(err) {
		t.Error("an empty env left a file")
	}
}

// Without a local theme or an API key, the script must leave the box's
// own choices alone -- not blank its theme or touch its approved keys --
// and it must work on a box whose ~/.claude.json doesn't exist yet.
// Approving the same key on every start must not grow the list.
func TestClaudeStateScriptKeepsBoxState(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("no jq")
	}
	runScript := func(home, script string) map[string]any {
		t.Helper()
		c := exec.Command("sh", "-c", script)
		c.Env = append(os.Environ(), "HOME="+home)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		data, err := os.ReadFile(filepath.Join(home, ".claude.json"))
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("%v: %s", err, data)
		}
		return got
	}

	// A fresh box: no file at all; a directory with shell and jq metacharacters.
	dir := `/w/it's "my" $app`
	got := runScript(t.TempDir(), StateScript([]string{dir}, "", ""))
	if got["hasCompletedOnboarding"] != true || got["projects"].(map[string]any)[dir].(map[string]any)["hasTrustDialogAccepted"] != true {
		t.Errorf("fresh box: %v", got)
	}
	if _, ok := got["theme"]; ok {
		t.Errorf("no local theme still set one: %v", got["theme"])
	}

	home := t.TempDir()
	write(t, filepath.Join(home, ".claude.json"), `{"theme":"light","customApiKeyResponses":{"approved":["OTHERKEYSUFFIX"]}}`)
	got = runScript(home, StateScript([]string{"/w/app"}, "", ""))
	if got["theme"] != "light" {
		t.Errorf("box theme overwritten: %v", got["theme"])
	}
	if !reflect.DeepEqual(got["customApiKeyResponses"], map[string]any{"approved": []any{"OTHERKEYSUFFIX"}}) {
		t.Errorf("approved keys touched without a key: %v", got["customApiKeyResponses"])
	}

	key := "sk-ant-api03-abcdefghijklmnopqrstuvwxyz"
	runScript(home, StateScript([]string{"/w/app"}, "", key))
	got = runScript(home, StateScript([]string{"/w/app"}, "", key))
	approved := got["customApiKeyResponses"].(map[string]any)["approved"].([]any)
	if !reflect.DeepEqual(approved, []any{"OTHERKEYSUFFIX", apiKeySuffix(key)}) {
		t.Errorf("approved after two starts: %v", approved)
	}
}

// Without jq the script can't mark onboarding done, and Claude then waits
// on its theme picker with the prompt never sent -- a detached run that
// does nothing. So it must fail (Prepare warns), not exit 0 as if it had
// worked: a plain Ubuntu VM had no jq, and nothing said so.
func TestClaudeStateScriptFailsWithoutJq(t *testing.T) {
	c := exec.Command("sh", "-c", StateScript([]string{"/w/app"}, "", ""))
	c.Env = []string{"PATH=" + stubs(t), "HOME=" + t.TempDir()}
	out, err := c.CombinedOutput()
	assert.Error(t, err, "no jq, yet the script said it worked")
	assert.Contains(t, string(out), "no jq")
}

// A workspace name goes into a git branch, a worktree path, a socket path and
// -- unquoted -- the worktree script's refs/heads/ check, so the pattern
// is the only thing keeping it a plain, short, branch-safe word.
func TestWorkspaceNamePattern(t *testing.T) {
	for _, ok := range []string{"auth", "fix-ci", "a", "9lives", strings.Repeat("a", 30)} {
		if !WorkspaceNamePattern.MatchString(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"", "-auth", "Auth", "fix_ci", "a b", "a/b", "a;rm -rf", "a..b", "a\nb", strings.Repeat("a", 31)} {
		if WorkspaceNamePattern.MatchString(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// A workspace needs a git repository to branch from: outside one the script
// must stop with a clear error and make nothing, not leave a stray
// <dir>@<name> directory behind.
func TestWorktreeScriptNeedsGit(t *testing.T) {
	root := t.TempDir()
	proj := filepath.Join(root, "app")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("sh", "-c", WorktreeScript(proj, "auth")).CombinedOutput()
	if err == nil {
		t.Fatalf("worked outside a git repository: %s", out)
	}
	if !strings.Contains(string(out), "workspaces need a git repository") {
		t.Errorf("error %q", out)
	}
	if _, err := os.Stat(WorkspaceDir(proj, "auth")); !os.IsNotExist(err) {
		t.Error("a worktree directory was made anyway")
	}
}

// A missing or unreadable ~/.claude.json must not block the session: the
// theme is a nicety, so every failure is an empty string, never an error.
func TestLocalClaudeTheme(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg := filepath.Join(home, ".claude.json")

	assert.Equal(t, "", LocalClaudeTheme(), "no file")
	require.NoError(t, os.WriteFile(cfg, []byte("{not json"), 0o600))
	assert.Equal(t, "", LocalClaudeTheme(), "bad json")
	require.NoError(t, os.WriteFile(cfg, []byte(`{"theme":"dark-daltonized"}`), 0o600))
	assert.Equal(t, "dark-daltonized", LocalClaudeTheme())
}
