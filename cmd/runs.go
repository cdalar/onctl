package cmd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/cdalar/onctl/pkg/controlplane"
	boxrun "github.com/cdalar/onctl/pkg/run"
)

// The sessions' connections and polling, which the Board and onctl agent
// ls read.

// --- connections ------------------------------------------------------------

// agentConns keeps one ssh connection per box for the view's life: the
// provider and key setup that makes it is a few API calls, and the
// connection is a control master that makes each poll cheap. A box that
// couldn't be reached is remembered (nil) and not tried again.
var agentConns = struct {
	sync.Mutex
	m map[string]*boxSSH
}{m: map[string]*boxSSH{}}

// agentConn is the connection to the box named name, nil when it can't
// be reached. A variable for tests.
var agentConn = func(ctx context.Context, name string) *boxSSH {
	agentConns.Lock()
	b, tried := agentConns.m[name]
	agentConns.Unlock()
	if tried {
		return b
	}
	b, err := openBox(ctx, name)
	if err != nil {
		b = nil
	} else if tuiOnScreen.Load() {
		b.Stderr = nil // the tui has the terminal: what ssh says would land on its screen
	}
	agentConns.Lock()
	agentConns.m[name] = b
	agentConns.Unlock()
	return b
}

// forgetConn drops the connection to the box named name, or that it
// couldn't be reached: a box seen down has neither once it's back, maybe at
// another address.
func forgetConn(name string) {
	agentConns.Lock()
	defer agentConns.Unlock()
	if b := agentConns.m[name]; b != nil {
		b.Close()
	}
	delete(agentConns.m, name)
}

// boxExists reports whether the provider has a box named name, running or
// not. A variable for tests.
var boxExists = func(name string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	vms, err := listClaudeVMs(ctx)
	return slices.ContainsFunc(vms, func(vm claudeVM) bool { return vm.name == name }), err
}

// pollRuns lists the runs: on boxes, what the server knows of its
// labelled boxes (a running one that reports nothing asked over ssh);
// elsewhere, the provider's VMs that onctl agent started runs on, the
// running ones asked over ssh.
func pollRuns() ([]boxrun.Run, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return runsSource().List(ctx)
}

// runsSource is where the runs are found, for the provider. A variable
// for tests.
var runsSource = func() controlplane.Runs {
	if onBoxes() {
		return &controlplane.Server{Client: newClient(), Connect: agentConn}
	}
	reg := boxrun.ReadRegistry()
	return &controlplane.Polled{
		Boxes: func(ctx context.Context) ([]boxrun.BoxInfo, error) {
			vms, err := listClaudeVMs(ctx)
			out := make([]boxrun.BoxInfo, 0, len(vms))
			for _, vm := range vms {
				if vm.state != "running" {
					forgetConn(vm.name)
				}
				out = append(out, boxrun.BoxInfo{Name: vm.name, State: vm.state})
			}
			return out, err
		},
		Ours:    func(name string) (string, bool) { repo, ok := reg[name]; return repo, ok },
		Connect: func(ctx context.Context, name string) *boxSSH { return agentConn(ctx, name) },
		Streams: statusStreams(),
	}
}

// boxStatusStreams are the status streams of this host's own boxes,
// which say what they are doing without ssh: a Firecracker box over its
// vsock device (boxrun.StatusPort), an Apple container over the socket
// `container` publishes of it (cloud.ACStatusSocket); statusChanged is
// told when one says something new.
var (
	boxStatusStreams = &controlplane.Streams{
		Dial: func(ctx context.Context, name string) (net.Conn, error) {
			switch p := provider.(type) {
			case *cloud.ProviderFC:
				return p.DialGuest(ctx, name, boxrun.StatusPort)
			case *cloud.ProviderAC:
				return p.DialStatus(ctx, name)
			}
			return nil, errors.New("not a box with a status stream")
		},
		Changed: func() {
			select {
			case statusChanged <- struct{}{}:
			default: // one is waiting to be read already
			}
		},
	}
	statusChanged = make(chan struct{}, 1)
)

// statusStreams is where running boxes' statuses come from without ssh:
// on -p fc and -p ac, their streams; elsewhere nil, and every box is
// asked.
func statusStreams() *controlplane.Streams {
	switch provider.(type) {
	case *cloud.ProviderFC, *cloud.ProviderAC:
		return boxStatusStreams
	}
	return nil
}

// notifyDesktop shows a desktop notification. A variable for tests.
var notifyDesktop = func(title, body string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("osascript", "-e", fmt.Sprintf("display notification %q with title %q sound name \"Glass\"", body, title)).Run()
	case "linux":
		_ = exec.Command("notify-send", title, body).Run()
	}
}
