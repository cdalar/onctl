package cmd

import (
	"context"
	"fmt"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"os/exec"
	"runtime"
	"sort"
	"sync"
	"time"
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
	var err error
	if onBoxes() {
		b, err = connectClaudeBox(ctx, name, false, false)
	} else {
		b, _, err = connectClaudeVM(ctx, name, false)
	}
	if err != nil {
		b = nil
	}
	agentConns.Lock()
	agentConns.m[name] = b
	agentConns.Unlock()
	return b
}

// pollRuns lists the runs: the provider's running VMs (on another
// provider than boxes, those started here) that hold a project.
func pollRuns() ([]boxrun.Run, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	vms, err := listClaudeVMs(ctx)
	if err != nil {
		return nil, err
	}
	reg := boxrun.ReadRegistry()
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		out []boxrun.Run
	)
	for _, vm := range vms {
		if _, ours := reg[vm.name]; vm.state != "running" || (!onBoxes() && !ours) {
			continue
		}
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			b := agentConn(ctx, name)
			if b == nil {
				return
			}
			raw, err := b.Output(ctx, boxrun.StatusScript())
			s, ok := boxrun.ParseStatus(name, string(raw))
			if err != nil {
				s, ok = boxrun.Run{Box: name, Repo: reg[name], Err: lastLine(err.Error())}, true
			}
			if !ok {
				return
			}
			mu.Lock()
			out = append(out, s)
			mu.Unlock()
		}(vm.name)
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Box < out[j].Box })
	return out, nil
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
