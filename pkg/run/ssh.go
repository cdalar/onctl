// Package run is what onctl does to run an agent (Claude Code and the
// other harnesses) on a box: reaching the box, copying a project, its
// git and its credentials there, workspaces and their sessions, wip
// refs and run status. The CLI's `onctl claude` and `onctl runs` are
// flags and output over it.
package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/term"
)

// SSH runs OpenSSH to one box: as root through `onctl ssh-proxy` for a
// boxes box, or at a VM's own address, with onctl's key and over one
// shared connection (ControlMaster), so each step after the first costs
// a round trip, not a new tunnel and handshake. OpenSSH rather than a Go
// client: git reaches the box through it (GitSSHCommand), an attach needs
// the local terminal, and a forward lives on a connection of its own.
type SSH struct {
	Name string
	// User, Host and Port are the ssh destination; Host is the box's name
	// (reached through the proxy) or a VM's address.
	User, Host string
	Port       int
	// Stderr gets what the box prints to stderr, and a Run's stdout. Nil
	// discards it.
	Stderr io.Writer

	args []string // everything before the remote command
}

// Stdio is the terminal an attach runs on.
type Stdio struct {
	In       io.Reader
	Out, Err io.Writer
}

// ErrNoSSH: there's no ssh binary on this machine.
var ErrNoSSH = errors.New("ssh isn't installed on this machine, and reaching a box needs it")

// NewBoxSSH is ssh to the boxes box name through proxy, the shell command
// ssh runs as its ProxyCommand with the box's name after it (onctl's
// `ssh-proxy -p boxes`), with key, whose directory also holds the control
// sockets.
func NewBoxSSH(name, key, proxy string) (*SSH, error) {
	if _, err := exec.LookPath("ssh"); err != nil {
		return nil, ErrNoSSH
	}
	control := filepath.Join(filepath.Dir(key), "cm-%C")
	return &SSH{Name: name, User: "root", Host: name, Port: 22, args: []string{
		// None of the user's ssh config applies -- least of all macOS's
		// SendEnv LC_*, which the box has no locales for.
		"-F", "/dev/null",
		"-i", key, "-o", "IdentitiesOnly=yes",
		// The tunnel is already authenticated end to end (your boxes
		// token, over TLS to the service), and every box has fresh host
		// keys, so there's nothing for known_hosts to add.
		"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR",
		"-o", "ProxyCommand=" + proxy + " " + ShellQuote(name),
		"-o", "ServerAliveInterval=30",
		"-o", "ControlMaster=auto", "-o", "ControlPath=" + control, "-o", "ControlPersist=60s",
		"root@" + name,
	}}, nil
}

// NewVMSSH is ssh to a VM at its own address, as user, with the key onctl
// created it with: the same options as a box's, less the proxy. Its
// control sockets are in ~/.onctl/claude.
func NewVMSSH(name, user, host string, port int, key string) (*SSH, error) {
	if _, err := exec.LookPath("ssh"); err != nil {
		return nil, ErrNoSSH
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	control := filepath.Join(home, CLI.Dir, "claude", "cm-%C")
	if err := os.MkdirAll(filepath.Dir(control), 0o700); err != nil {
		return nil, err
	}
	return &SSH{Name: name, User: user, Host: host, Port: port, args: []string{
		"-F", "/dev/null",
		"-i", key, "-o", "IdentitiesOnly=yes",
		// A VM onctl made has host keys nothing here has seen; a resumed
		// Hetzner VM has new ones at the same address.
		"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR",
		"-o", "ServerAliveInterval=30",
		"-o", "ControlMaster=auto", "-o", "ControlPath=" + control, "-o", "ControlPersist=60s",
		// Port as an option, not -p: scp reads these too (onctl cp), and
		// its -p means something else.
		"-o", "Port=" + strconv.Itoa(port),
		user + "@" + host,
	}}, nil
}

// NewSSH is ssh to name with args: ssh's options, then the destination
// last (user@host). The constructors above use it with theirs.
func NewSSH(name string, args ...string) *SSH {
	return &SSH{Name: name, Host: name, Port: 22, args: args}
}

// BoxRemoteURL is a boxes box's dir as a git remote URL. The host is
// <box>.box, so plain git reaches it too with the ssh config the README
// suggests (Host *.box, ProxyCommand onctl ssh-proxy -p boxes %n).
func BoxRemoteURL(name, dir string) string {
	return "root@" + name + ".box:" + dir
}

// RemoteURL is dir on the box as a git remote URL: BoxRemoteURL for a
// boxes box, the VM's address otherwise.
func (b *SSH) RemoteURL(dir string) string {
	if b.Host == b.Name {
		return BoxRemoteURL(b.Name, dir)
	}
	if b.Port == 22 {
		return b.User + "@" + b.Host + ":" + dir
	}
	return fmt.Sprintf("ssh://%s@%s:%d%s", b.User, b.Host, b.Port, dir)
}

func (b *SSH) stderr() io.Writer {
	if b.Stderr == nil {
		return io.Discard
	}
	return b.Stderr
}

// Run runs a command on the box, with stdin from in (nil for none) and
// its output passed to Stderr.
func (b *SSH) Run(ctx context.Context, command string, in io.Reader) error {
	cmd := exec.CommandContext(ctx, "ssh", append(append([]string{"-o", "BatchMode=yes"}, b.args...), command)...)
	cmd.Stdin = in
	cmd.Stdout, cmd.Stderr = b.stderr(), b.stderr()
	return cmd.Run()
}

// RunWith is Run with extra ssh arguments -- a socket forward -- on a
// connection of its own, like Attach: the shared control master doesn't
// carry a forward opened after it. Without extra it is Run.
func (b *SSH) RunWith(ctx context.Context, extra []string, command string) error {
	if len(extra) == 0 {
		return b.Run(ctx, command, nil)
	}
	cmd := exec.CommandContext(ctx, "ssh", b.runWithArgs(extra, command)...)
	cmd.Stdout, cmd.Stderr = b.stderr(), b.stderr()
	return cmd.Run()
}

func (b *SSH) runWithArgs(extra []string, command string) []string {
	argv := append([]string{"-o", "BatchMode=yes", "-o", "ControlPath=none", "-o", "ExitOnForwardFailure=no"}, extra...)
	return append(append(argv, b.args...), command)
}

// StreamTo runs a command on the box with its stdout going to w and its
// stderr to Stderr, until it ends or ctx is cancelled (logs -f, a tar
// coming back).
func (b *SSH) StreamTo(ctx context.Context, command string, w io.Writer) error {
	cmd := exec.CommandContext(ctx, "ssh", append(append([]string{"-o", "BatchMode=yes"}, b.args...), command)...)
	cmd.Stdout, cmd.Stderr = w, b.stderr()
	return cmd.Run()
}

// Args is ssh's options for the box, then its destination (user@host)
// last: for a program that runs ssh's kin itself (scp, sftp).
func (b *SSH) Args() []string { return slices.Clone(b.args) }

// Output runs a command on the box and returns its stdout; stderr goes to
// Stderr.
func (b *SSH) Output(ctx context.Context, command string) ([]byte, error) {
	return b.OutputWith(ctx, command, nil)
}

// OutputWith is Output with stdin from in.
func (b *SSH) OutputWith(ctx context.Context, command string, in io.Reader) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "ssh", append(append([]string{"-o", "BatchMode=yes"}, b.args...), command)...)
	cmd.Stdin = in
	cmd.Stderr = b.stderr()
	return cmd.Output()
}

// Probe checks the connection, quietly: a booting VM refuses or resets it.
func (b *SSH) Probe(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "ssh", append(append([]string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}, b.args...), "true")...)
	return cmd.Run()
}

// GitSSHCommand is ssh as git should run it to reach the box (for
// GIT_SSH_COMMAND): everything but the destination, which git adds from
// the remote's URL.
func (b *SSH) GitSSHCommand() string {
	words := []string{"ssh", "-o", "BatchMode=yes"}
	for _, a := range b.args[:len(b.args)-1] {
		words = append(words, ShellQuote(a))
	}
	return strings.Join(words, " ")
}

// Attach runs command on the box with a terminal on stdio, returning when
// it ends, with extra ssh arguments (a socket forward). It gets a
// connection of its own rather than sharing the control master, so a
// forward lives exactly as long as the attach: ssh takes the first value
// of an option it's given, so ControlPath=none here beats the shared one.
// The command exiting non-zero (detaching, quitting) isn't an error; ssh
// losing the connection (its own exit status, 255) is ErrConnectionLost,
// with the terminal reset from what the program on the box left on.
func (b *SSH) Attach(ctx context.Context, command string, extra []string, stdio Stdio) error {
	cmd := exec.CommandContext(ctx, "ssh", b.AttachArgs(command, extra)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdio.In, stdio.Out, stdio.Err
	// The box has terminfo for the common terminals, not for every one
	// (xterm-ghostty, xterm-kitty), and tmux won't start without it.
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	err := cmd.Run()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if exitErr.ExitCode() == 255 {
			if f, ok := stdio.Out.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
				_, _ = f.WriteString(terminalReset)
			}
			return ErrConnectionLost
		}
		return nil
	}
	return err
}

// ErrConnectionLost: ssh lost its connection to the box, as opposed to
// the session ending or you detaching.
var ErrConnectionLost = errors.New("connection to the box lost")

// terminalReset turns off what a full-screen program on the box (Claude,
// tmux, herdr) turns on in your terminal and couldn't turn off when the
// connection dropped under it: mouse reporting -- left on, moving the
// mouse types escape codes like 35;94;27M at your prompt -- focus events
// and bracketed paste; and leaves the alternate screen, cursor shown.
const terminalReset = "\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?1015l" +
	"\x1b[?1004l\x1b[?2004l\x1b[?1049l\x1b[?25h"

// Reachable reports whether command succeeds on the box, or an error if
// the box can't be reached (ssh's exit status 255). Quietly: while the
// network is down, ssh's complaints would only repeat that.
func (b *SSH) Reachable(ctx context.Context, command string) (bool, error) {
	err := exec.CommandContext(ctx, "ssh", append(append([]string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=15"}, b.args...), command)...).Run()
	if ctx.Err() != nil {
		// ssh was killed for it, which isn't the box answering.
		return false, ctx.Err()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() != 255 && exitErr.ExitCode() != -1 {
		return false, nil // reached the box; the command said no
	}
	return err == nil, err
}

// AttachArgs is the ssh argv for an Attach, for a caller that runs ssh
// itself (the tui hands its terminal over to it). A dead connection is
// given up on after 30s rather than the shared one's 90s (ssh takes an
// option's first value), so an attach reconnects soon after the network
// is back.
func (b *SSH) AttachArgs(command string, extra []string) []string {
	argv := append([]string{"-t", "-o", "ControlPath=none", "-o", "ExitOnForwardFailure=no",
		"-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=3"}, extra...)
	return append(append(argv, b.args...), command)
}

// Close ends the shared ssh connection.
func (b *SSH) Close() {
	_ = exec.Command("ssh", append(append([]string{"-O", "exit"}, b.args[:len(b.args)-1]...), b.args[len(b.args)-1])...).Run()
}

// say writes a progress line to w; nil w says nothing.
func say(w io.Writer, format string, args ...any) {
	if w != nil {
		_, _ = fmt.Fprintf(w, format+"\n", args...)
	}
}

// ShellQuote quotes s for a POSIX shell.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
