package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSSHProxyHost(t *testing.T) {
	for in, want := range map[string]string{"my-box.box": "my-box", "my-box": "my-box", ".box": ""} {
		if got := sshProxyHost(in); got != want {
			t.Errorf("sshProxyHost(%q) = %q, want %q", in, got, want)
		}
	}
}

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v: %s", args, err, out)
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

func TestIsClaudeCommand(t *testing.T) {
	if !isClaudeCommand(claudeCmd) {
		t.Error("claude itself")
	}
	for _, sub := range claudeCmd.Commands() {
		if !isClaudeCommand(sub) {
			t.Errorf("claude %s", sub.Name())
		}
	}
	if isClaudeCommand(sshCmd) || isClaudeCommand(rootCmd) {
		t.Error("ssh and the root aren't claude commands")
	}
}

// `onctl claude` was the command's name until it ran OpenCode too: the
// alias keeps scripts, the Claude Code plugin and muscle memory working,
// while help lists only `agent`.
func TestAgentCommandKeepsClaudeAlias(t *testing.T) {
	for _, name := range []string{"agent", "claude"} {
		c, _, err := rootCmd.Find([]string{name, "ls"})
		if err != nil || c != claudeLsCmd {
			t.Errorf("onctl %s ls found %v (err %v), want the agent ls command", name, c, err)
		}
	}
	if claudeCmd.Name() != "agent" {
		t.Errorf("command name = %q, want agent", claudeCmd.Name())
	}
}
