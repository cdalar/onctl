package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A forward rides on a connection of its own, like an attach: the shared
// control master was opened without it.
func TestRunWithArgs(t *testing.T) {
	b := NewSSH("b", "-o", "ControlPath=/cm", "root@b")
	got := strings.Join(b.runWithArgs([]string{"-R", "/r:/l"}, "git clone"), " ")
	for _, want := range []string{"-o ControlPath=none", "-R /r:/l", "-o ControlPath=/cm root@b git clone"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
	if !strings.Contains(got, "ControlPath=none -o ExitOnForwardFailure=no -R") || strings.Index(got, "ControlPath=none") > strings.Index(got, "ControlPath=/cm") {
		t.Errorf("the connection's own options must come first: %q", got)
	}
}

func TestGitSSHCommandLeavesTheHostToGit(t *testing.T) {
	b := NewSSH("x", "-i", "/k ey", "-o", "ProxyCommand='/b' ssh-proxy 'x'", "root@x")
	got := b.GitSSHCommand()
	if strings.Contains(got, "root@x") {
		t.Fatalf("%q includes the destination; git adds it from the URL", got)
	}
	// It must survive the shell git runs it through.
	out, err := exec.Command("sh", "-c", "set -- "+strings.TrimPrefix(got, "ssh ")+`; printf '[%s]' "$@"`).Output()
	if err != nil {
		t.Fatal(err)
	}
	if want := `[-o][BatchMode=yes][-i][/k ey][-o][ProxyCommand='/b' ssh-proxy 'x']`; string(out) != want {
		t.Fatalf("got %s, want %s", out, want)
	}
}

func TestAttachArgsGetTheirOwnConnection(t *testing.T) {
	b := NewSSH("x", "-o", "ControlMaster=auto", "-o", "ControlPath=/tmp/cm", "root@x")
	got := b.AttachArgs("tmux", []string{"-R", "/root/.boxctl/gh.sock:/tmp/s"})
	none, shared := slices.Index(got, "ControlPath=none"), slices.Index(got, "ControlPath=/tmp/cm")
	if none < 0 || shared < 0 || none > shared {
		t.Fatalf("ssh takes an option's first value; ControlPath=none must come before the shared one: %v", got)
	}
	if got[len(got)-2] != "root@x" || got[len(got)-1] != "tmux" || !slices.Contains(got, "-R") {
		t.Fatalf("got %v", got)
	}
}

// Git must reach a box through the proxy (the .box host) and a VM at its
// address, with the port only when it isn't ssh's.
func TestRemoteURL(t *testing.T) {
	cases := []struct {
		box  SSH
		want string
	}{
		{SSH{Name: "claude-x", User: "root", Host: "claude-x", Port: 22}, "root@claude-x.box:/Users/me/x"},
		{SSH{Name: "claude-x", User: "root", Host: "10.0.0.5", Port: 22}, "root@10.0.0.5:/Users/me/x"},
		{SSH{Name: "claude-x", User: "root", Host: "10.0.0.5", Port: 2222}, "ssh://root@10.0.0.5:2222/Users/me/x"},
	}
	for _, c := range cases {
		if got := c.box.RemoteURL("/Users/me/x"); got != c.want {
			t.Errorf("%+v: got %q, want %q", c.box, got, c.want)
		}
	}
}

// StreamTo hands the box's stdout to the writer (a log followed, a tar
// coming back) rather than to Stderr; Args is a copy, ending with the
// destination, for scp.
func TestStreamToAndArgs(t *testing.T) {
	bin := t.TempDir()
	write(t, filepath.Join(bin, "ssh"), "#!/bin/sh\necho out; echo err >&2\n")
	if err := os.Chmod(filepath.Join(bin, "ssh"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	var out, errOut strings.Builder
	b := NewSSH("x", "-o", "A=b", "root@x")
	b.Stderr = &errOut
	if err := b.StreamTo(t.Context(), "logs", &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "out\n" || errOut.String() != "err\n" {
		t.Fatalf("stdout %q, stderr %q", out.String(), errOut.String())
	}
	args := b.Args()
	if args[len(args)-1] != "root@x" {
		t.Fatalf("args %v", args)
	}
	args[0] = "changed"
	if b.Args()[0] != "-o" {
		t.Fatal("Args isn't a copy")
	}
}

// An attach notices a dead connection within half a minute (and the
// run reconnects): its keep-alives come before any the ssh was made
// with, since ssh takes an option's first value.
func TestAttachArgsDetectADeadConnectionSooner(t *testing.T) {
	b := NewSSH("x", "-o", "ServerAliveInterval=30", "root@x")
	got := b.AttachArgs("tmux", nil)
	if i, j := slices.Index(got, "ServerAliveInterval=10"), slices.Index(got, "ServerAliveInterval=30"); i < 0 || i > j {
		t.Fatalf("ssh takes an option's first value; the attach's must come first: %v", got)
	}
}

// onctl cp hands these options to scp, where -p is not the port (it
// keeps modification times, and the number after it would be read as a
// file to copy). -o Port= means the same to ssh, scp and git.
func TestVMSSHNamesThePortAsAnOption(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh")
	}
	t.Setenv("HOME", t.TempDir())
	b, err := NewVMSSH("vm", "root", "203.0.113.7", 2222, "/k")
	if err != nil {
		t.Fatal(err)
	}
	args := b.Args()
	if !slices.Contains(args, "Port=2222") || slices.Contains(args, "-p") {
		t.Errorf("args = %v", args)
	}
}
