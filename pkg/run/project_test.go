package run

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
		if got := BoxName(dir); got != want {
			t.Errorf("claudeBoxName(%q) = %q, want %q", dir, got, want)
		}
	}
}

// TestProjectCheck runs the box-side project check for real. The mux
// marker is pointed away too: on a box with a session of its own, the
// check would otherwise report that box's multiplexer.
func TestProjectCheck(t *testing.T) {
	boxPaths(t)
	root := t.TempDir()
	marker := filepath.Join(root, "boxctl", "project")
	proj := filepath.Join(root, "work", "my proj")

	if got := sh(t, projectCheckScriptAt(marker, proj)); got != "copy" {
		t.Fatalf("empty box: %q", got)
	}
	// After a copy (or on a box from before the marker): recorded.
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := sh(t, projectCheckScriptAt(marker, proj)); got != "ok" {
		t.Fatalf("project there: %q", got)
	}
	if b, _ := os.ReadFile(marker); string(b) != proj {
		t.Fatalf("marker = %q", b)
	}
	other := filepath.Join(root, "elsewhere")
	if got := sh(t, projectCheckScriptAt(marker, other)); got != "other "+proj {
		t.Fatalf("another project: %q", got)
	}
}

// TestRootLoginScript runs the script that lets root in on a cloud VM,
// with sudo stubbed out and the paths pointed at a temp directory. The
// VM's root already has the same key, restricted by cloud-init to print
// "please login as ubuntu" -- the line sshd would match first -- so the
// script must replace it, keep other keys, and allow root key logins in
// both the drop-in and sshd_config.
func TestRootLoginScript(t *testing.T) {
	bin := t.TempDir()
	write(t, filepath.Join(bin, "sudo"), "#!/bin/sh\nshift\nexec \"$@\"\n") // drops -n
	if err := os.Chmod(filepath.Join(bin, "sudo"), 0o755); err != nil {
		t.Fatal(err)
	}
	home, sshd := t.TempDir(), t.TempDir()
	const ours = "ssh-ed25519 AAAAC3ours onctl"
	const other = "ssh-ed25519 AAAAC3other someone-else"
	restricted := `command="echo Please login as ubuntu" ` + ours
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(home, ".ssh", "authorized_keys"), restricted+"\n"+other+"\n")
	if err := os.MkdirAll(filepath.Join(sshd, "sshd_config.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(sshd, "sshd_config"), "Include sshd_config.d/*.conf\n#PermitRootLogin prohibit-password\nPermitRootLogin no\n")

	c := exec.Command("sh", "-c", rootLoginScriptAt(home, sshd, ours))
	c.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}

	keys, _ := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
	if got, want := strings.TrimSpace(string(keys)), other+"\n"+ours; got != want {
		t.Errorf("authorized_keys:\n%s\nwant:\n%s", got, want)
	}
	dropIn, err := os.ReadFile(filepath.Join(sshd, "sshd_config.d", "00-onctl-claude.conf"))
	if err != nil || strings.TrimSpace(string(dropIn)) != "PermitRootLogin prohibit-password" {
		t.Errorf("drop-in: %q, %v", dropIn, err)
	}
	conf, _ := os.ReadFile(filepath.Join(sshd, "sshd_config"))
	if strings.Contains(string(conf), "PermitRootLogin no") || !strings.Contains(string(conf), "PermitRootLogin prohibit-password") {
		t.Errorf("sshd_config still forbids root:\n%s", conf)
	}
	// Run again: the key must not be added twice.
	c = exec.Command("sh", "-c", rootLoginScriptAt(home, sshd, ours))
	c.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("second run: %v: %s", err, out)
	}
	keys, _ = os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
	if n := strings.Count(string(keys), ours); n != 1 {
		t.Errorf("key appears %d times after a second run", n)
	}
}

// TestClaudeSessions: --mux against the box's other multiplexer is
// refused while any Claude session runs there, not just the one being
// started -- starting moves the box's record, and the others would be
// looked for in the wrong place (shown stopped, started a second time).
// Sessions that aren't Claude's don't count.
func TestClaudeSessions(t *testing.T) {
	got := Sessions(Tmux{}, "work 1700000000\nclaude-auth 1700000001\nclaudex 1700000002\nclaude 1700000003\n")
	if strings.Join(got, ",") != "claude,claude-auth" {
		t.Errorf("tmux: %v", got)
	}
	list := `{"result":{"workspaces":[{"agent_status":"idle","label":"claude-auth","workspace_id":"w1"},{"agent_status":"-","label":"notes","workspace_id":"w2"}]}}`
	if got := Sessions(Herdr{}, list); strings.Join(got, ",") != "claude-auth" {
		t.Errorf("herdr: %v", got)
	}
	if got := Sessions(Herdr{}, ""); len(got) != 0 {
		t.Errorf("no server: %v", got)
	}
}

// TestProjectCheckReportsTheMux: the project check also says which
// multiplexer the box's sessions run in, when one has started.
func TestProjectCheckReportsTheMux(t *testing.T) {
	marker, _ := boxPaths(t)
	proj := t.TempDir()
	projectMarker := filepath.Join(t.TempDir(), "project")
	status, boxMux := parseProjectCheck(sh(t, projectCheckScriptAt(projectMarker, proj)))
	if status != "ok" || boxMux != "" {
		t.Errorf("before any session: %q %q", status, boxMux)
	}
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("herdr"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, boxMux = parseProjectCheck(sh(t, projectCheckScriptAt(projectMarker, proj)))
	if status != "ok" || boxMux != "herdr" {
		t.Errorf("with a herdr session: %q %q", status, boxMux)
	}
}
