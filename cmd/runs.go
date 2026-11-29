package cmd

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/cdalar/onctl/pkg/controlplane"
	boxrun "github.com/cdalar/onctl/pkg/run"
)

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
	}
	agentConns.Lock()
	agentConns.m[name] = b
	agentConns.Unlock()
	return b
}

// pollRuns lists the runs: on boxes, what the server knows of its
// labelled boxes (a running one that reports nothing asked over ssh);
// elsewhere, the provider's running VMs that onctl started runs on,
// asked over ssh.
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
				out = append(out, boxrun.BoxInfo{Name: vm.name, State: vm.state})
			}
			return out, err
		},
		Ours:    func(name string) (string, bool) { repo, ok := reg[name]; return repo, ok },
		Connect: func(ctx context.Context, name string) *boxSSH { return agentConn(ctx, name) },
	}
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

// runStartArgs is the `onctl claude` command line that starts a
// run: repo cloned on the new box, Claude in herdr (for its status),
// the GitHub token stored there (a detached Claude has no forwarding to
// open its PR with), and the task's description as the first message.
func runStartArgs(repo, box, task string) []string {
	return tuiChildArgs("claude", "--repo", repo, "--box", box, "--mux", "herdr",
		"--github", githubStore, "--detach", "--prompt", task+boxrun.PRInstruction)
}
