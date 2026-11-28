package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeBoxName(t *testing.T) {
	cases := map[string]string{
		"/Users/cd/src/boxctl-vms":                "claude-boxctl-vms",
		"/home/x/My Project":                      "claude-my-project",
		"/tmp/a-very-long-project-directory-name": "claude-a-very-long-project",
		"/tmp/--weird--":                          "claude-weird",
		"/tmp/日本":                                 "claude-project",
	}
	for dir, want := range cases {
		if got := claudeBoxName(dir); got != want {
			t.Errorf("claudeBoxName(%q) = %q, want %q", dir, got, want)
		}
	}
}

func TestSSHProxyHost(t *testing.T) {
	for in, want := range map[string]string{"my-box.box": "my-box", "my-box": "my-box", ".box": ""} {
		if got := sshProxyHost(in); got != want {
			t.Errorf("sshProxyHost(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestSessionCommandQuoting runs the generated command line through a
// real shell, so a prompt with quotes or $ reaches claude intact.
func TestSessionCommandQuoting(t *testing.T) {
	s := newWorkspace("/Users/me/my proj", "")
	prompt := `fix "it" -- don't touch $HOME`
	line := s.commandLine(prompt, []string{"--model", "opus"})
	cmd := (tmuxMux{}).start(s, line, false)
	if !strings.Contains(cmd, "; tmux -u new-session -A -s claude -c '/Users/me/my proj' ") {
		t.Fatalf("got %q", cmd)
	}
	if !strings.Contains((tmuxMux{}).start(s, line, true), " -d -s claude ") {
		t.Fatal("detached mode doesn't use -d")
	}
	// Replay what tmux hands sh -c, with a claude that prints its words.
	bin := t.TempDir()
	write(t, filepath.Join(bin, "claude"), "#!/bin/sh\nprintf '[%s]' \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := exec.Command("sh", "-c", line)
	c.Env = append(os.Environ(), "HOME="+t.TempDir(), "PATH="+bin+":/usr/bin:/bin")
	out, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	if want := `[--model][opus][` + prompt + `]`; string(out) != want {
		t.Fatalf("claude would get %s, want %s", out, want)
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

// ONCTL_CLOUD alone must pick the provider for onctl claude: the boxes
// default is for when nothing is chosen, not an override of the env var.
func TestClaudeProvider(t *testing.T) {
	if got := claudeProvider("", ""); got != "boxes" {
		t.Errorf("nothing set: got %q, want boxes", got)
	}
	if got := claudeProvider("hetzner", ""); got != "hetzner" {
		t.Errorf("-p hetzner: got %q", got)
	}
	// ONCTL_CLOUD=ac: the flag stays empty, so checkCloudProvider reads
	// the env var and the Apple container provider is used, not boxes.
	if got := claudeProvider("", "ac"); got != "" {
		t.Errorf("ONCTL_CLOUD=ac: got %q, want the flag left empty", got)
	}
	// -p wins over ONCTL_CLOUD, as it does for every other command.
	if got := claudeProvider("boxes", "ac"); got != "boxes" {
		t.Errorf("-p boxes with ONCTL_CLOUD=ac: got %q", got)
	}
}
