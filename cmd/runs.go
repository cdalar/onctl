package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Claude's runs on boxes, for the tui's :runs view (tuiruns.go): a
// proof of concept of working the way herdr does, each run a box of
// its own. A new run is `onctl claude --repo` detached on a new box,
// in herdr (whose agent status says when Claude is waiting) with a
// GitHub token stored there (so Claude can open the PR it's asked to
// open when it's done). The view polls every box over ssh, and a desktop
// notification goes out when a Claude starts waiting for you. On a
// provider other than boxes only the VMs started from the view are
// polled: connecting to a VM gives root ssh on it (connectClaudeVM),
// which isn't for VMs onctl claude never touched.

// runPRInstruction is added to every task's description: making the PR
// is the point of the run, and writing its title and body is Claude's to do.
const runPRInstruction = "\n\nWhen the task is done: commit your work on the current branch, push it to origin, and open a pull request with `gh pr create`, with a clear title and a body that says what changed and why. Then reply with the pull request's URL."

// boxRun is a run: a box with a Claude project on it, as the list shows
// it. (Not `run`: the package's tests have a run helper.)
type boxRun struct {
	box, repo, dir, branch, mux, status, pr, err string
}

// waiting reports whether Claude needs you: herdr's blocked (asking for
// a permission, a question) or done (finished its turn).
func (s boxRun) waiting() bool { return s.status == "blocked" || s.status == "done" }

// newlyWaiting is the runs that started waiting since the last poll,
// whose statuses were prev (nil on the first poll: nothing is new then,
// or every waiting run would notify each time the view opens).
func newlyWaiting(prev map[string]string, now []boxRun) []boxRun {
	if prev == nil {
		return nil
	}
	var out []boxRun
	for _, s := range now {
		if was, seen := prev[s.box]; s.waiting() && (!seen || was != s.status) {
			out = append(out, s)
		}
	}
	return out
}

// boxGH is the box's own gh, not the image's wrapper (as in
// claudegithub.go). A var so tests can point it at a stand-in: CI runners
// have a real gh at /usr/bin/gh.
var boxGH = "/usr/bin/gh"

// runStatusScript prints what the list shows of the box's project as
// key=value lines, or nothing on a box without one.
func runStatusScript() string {
	return `d=$(cat ` + projectMarker + ` 2>/dev/null); [ -n "$d" ] || exit 0
gh=` + shellQuote(boxGH) + `; [ -x "$gh" ] || gh=gh
echo "dir=$d"
echo "mux=$(cat ` + boxrun.MuxMarker + ` 2>/dev/null)"
echo "origin=$(git -C "$d" remote get-url origin 2>/dev/null)"
echo "branch=$(git -C "$d" branch --show-current 2>/dev/null)"
echo "pr=$(cd "$d" && timeout 5 "$gh" pr view --json url -q .url 2>/dev/null)"
echo "herdr=$(herdr workspace list 2>/dev/null | tr -d '\n')"`
}

// parseRunStatus reads runStatusScript's output for the box named
// box; ok is false when the box holds no project.
func parseRunStatus(box, out string) (s boxRun, ok bool) {
	kv := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, found := strings.Cut(line, "="); found {
			kv[k] = strings.TrimSpace(v)
		}
	}
	if kv["dir"] == "" {
		return s, false
	}
	s = boxRun{box: box, dir: kv["dir"], branch: kv["branch"], mux: kv["mux"], pr: kv["pr"], repo: originRepo(kv["origin"])}
	switch s.mux {
	case "herdr":
		s.status = boxrun.Herdr{}.ParseList(kv["herdr"])[boxrun.MainSession]
		if s.status == "" {
			s.status = "stopped"
		}
	case "":
		s.status = "not started"
	default:
		s.status = s.mux // tmux tells nothing of what Claude is doing
	}
	return s, true
}

// originRepo is a GitHub remote URL as owner/name, or the URL itself.
func originRepo(url string) string {
	for _, prefix := range []string{"git@github.com:", "ssh://git@github.com/", "https://github.com/"} {
		if rest, ok := strings.CutPrefix(url, prefix); ok {
			return strings.TrimSuffix(rest, ".git")
		}
	}
	return url
}

// --- boxes started here, and connections -------------------------------------

// agentsRegistryPath, ~/.onctl/agents.json, lists the boxes started from
// this view (box name -> repo). A variable for tests.
var agentsRegistryPath = func() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".onctl", "agents.json"), nil
}

func readAgentsRegistry() map[string]string {
	reg := map[string]string{}
	if p, err := agentsRegistryPath(); err == nil {
		if data, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(data, &reg)
		}
	}
	return reg
}

func addToAgentsRegistry(box, repo string) error {
	p, err := agentsRegistryPath()
	if err != nil {
		return err
	}
	reg := readAgentsRegistry()
	reg[box] = repo
	data, err := json.Marshal(reg)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o600)
}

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
func pollRuns() ([]boxRun, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	vms, err := listClaudeVMs(ctx)
	if err != nil {
		return nil, err
	}
	reg := readAgentsRegistry()
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		out []boxRun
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
			raw, err := b.Output(ctx, runStatusScript())
			s, ok := parseRunStatus(name, string(raw))
			if err != nil {
				s, ok = boxRun{box: name, repo: reg[name], err: lastLine(err.Error())}, true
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
	sort.Slice(out, func(i, j int) bool { return out[i].box < out[j].box })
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
		"--github", githubStore, "--detach", "--prompt", task+runPRInstruction)
}

// runAttachScript is what attaching runs on the box: herdr focused on
// the run's herdr workspace, or its tmux session.
func runAttachScript(s boxRun) string {
	if s.mux != "herdr" {
		return "exec tmux -u attach -t =" + boxrun.MainSession
	}
	return `ws=$(herdr workspace list 2>/dev/null | grep -o ` + shellQuote(`"label":"`+boxrun.MainSession+`"[^}]*"workspace_id":"[^"]*"`) + ` | sed 's/.*"workspace_id":"//; s/"$//')
[ -z "$ws" ] || herdr workspace focus "$ws" >/dev/null
exec herdr`
}

// openPRScript pushes the box's branch and opens a pull request from
// what's committed, printing its URL (the existing one's, if there is).
func openPRScript(dir string) string {
	return `cd ` + shellQuote(dir) + ` || exit 1
gh=` + shellQuote(boxGH) + `; [ -x "$gh" ] || gh=gh
git push -u origin HEAD >&2 || exit 1
url=$("$gh" pr view --json url -q .url 2>/dev/null) || { "$gh" pr create --fill >&2 && url=$("$gh" pr view --json url -q .url); } && echo "$url"`
}
