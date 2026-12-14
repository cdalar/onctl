package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/util/duration"

	"github.com/cdalar/onctl/pkg/backlog"
	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/controlplane"
	boxrun "github.com/cdalar/onctl/pkg/run"
)

// `onctl runs`: every run, the backlog's and the rest, one row each. A
// backlog run's row comes from the backlog file (each item keeps its
// runs), joined to the box listing for how a run that's going is doing.
// Every other run is a box onctl claude made outside the backlog, told
// from its labels and run_status alone.
//
// A run has a kind. An unattended run's box is labeled with it (code,
// ci_fix, conflict_fix or change); an interactive run's with what made
// its box (session, box or repo).

// runInteractive is the kind of a run someone is attached to.
const runInteractive = "interactive"

// runKind is the kind of vm's run, "" for a box onctl claude didn't make.
func runKind(vm boxesapi.VM) string {
	switch run := vm.Labels[boxrun.LabelRun]; backlog.Kind(run) {
	case "":
		return ""
	case backlog.Code, backlog.CIFix, backlog.ConflictFix, backlog.Change:
		return run
	}
	return runInteractive
}

var runsCmd = &cobra.Command{
	Use:   "runs",
	Short: "List every run, going and ended",
	Long: `Every run, one row each: the backlog's (ITEM is the backlog item) and
every other run onctl claude started -- an unattended --task, --issue or
--pr run, or an interactive one -- going first, then the newest first.
KIND is interactive, code (a new branch, ending in a pull request), or a
follow-up on a pull request's branch: ci_fix, conflict_fix or change.
A run that's going shows how its box says it's doing; one that ended
shows how it ended (done, failed, lost or killed). A run outside the
backlog is listed while its box is there. Runs are on the boxes service,
so this needs no -p.`,
	Args: cobra.NoArgs,
	RunE: runRuns,
}

func init() {
	addOutputFlag(runsCmd)
	rootCmd.AddCommand(runsCmd)
}

// runsRow is a row of onctl runs: a backlog run's, or a box's run (item 0).
type runsRow struct {
	item                   int
	repo, kind, box, state string
	started                time.Time
	ended                  *time.Time
	going                  bool
	err                    string
}

func (r runsRow) cells() []string {
	item := "-"
	if r.item != 0 {
		item = "#" + strconv.Itoa(r.item)
	}
	age := "-"
	if !r.started.IsZero() {
		age = duration.HumanDuration(time.Since(r.started))
	}
	return []string{item, r.repo, r.kind, r.box, r.state, age}
}

// runState is the STATE cell of a backlog run: how an ended run ended, or
// how a run that's going is doing by its box -- the status the box
// reported, else the box's state. With no box: "starting" until onctl
// claude has made it, "gone" after (the next pass ends it as lost), "?"
// when the boxes couldn't be listed (boxes is nil).
func runState(r backlog.Run, boxes map[string]backlog.Box) string {
	if r.Ended != nil {
		return r.Outcome
	}
	if boxes == nil {
		return "?"
	}
	b, ok := boxes[r.Box]
	switch {
	case !ok && r.Launched:
		return "gone"
	case !ok:
		return "starting"
	case b.Status != "":
		return b.Status
	}
	return b.State
}

// projectText is the repository of a box's run (the first, "+N" for the
// rest of a workspace's), or its project directory's name; "-" for none.
func projectText(vm boxesapi.VM) string {
	if r := vm.Labels[boxrun.LabelRepo]; r != "" {
		repos := strings.Split(r, ",")
		if len(repos) > 1 {
			return fmt.Sprintf("%s +%d", repos[0], len(repos)-1)
		}
		return r
	}
	if p := vm.Labels[boxrun.LabelProject]; p != "" {
		return filepath.Base(p)
	}
	return "-"
}

// allRuns are onctl runs' rows: q's runs, and the run of every box in vms
// that onctl claude made outside the backlog; going first, then the
// newest first. vms is nil when the boxes couldn't be listed.
func allRuns(q *backlog.Backlog, vms []boxesapi.VM) []runsRow {
	var boxes map[string]backlog.Box
	if vms != nil {
		boxes = backlog.BoxesOf(vms)
	}
	var rows []runsRow
	for _, it := range q.Items {
		for _, r := range it.Runs {
			rows = append(rows, runsRow{item: it.ID, repo: it.Repo, kind: string(r.Kind), box: r.Box, state: runState(r, boxes),
				started: r.Started, ended: r.Ended, going: r.Ended == nil, err: r.Error})
		}
	}
	for _, vm := range vms {
		kind := runKind(vm)
		if kind == "" || vm.Labels[boxrun.LabelBacklog] != "" {
			continue
		}
		row := runsRow{repo: projectText(vm), kind: kind, box: vm.Name, state: vm.State, started: vm.CreatedAt, going: true}
		if st, err := boxrun.ParseReportedStatus(vm.RunStatus); err == nil && st != nil && st.Status != "" {
			row.state, row.going, row.err = st.Status, !taskFinished(st), st.Error
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.going != b.going {
			return a.going
		}
		return a.started.After(b.started)
	})
	return rows
}

// runJSON is a row of onctl runs -o json.
type runJSON struct {
	Item    int        `json:"item,omitempty"`
	Repo    string     `json:"repo"`
	Kind    string     `json:"kind"`
	Box     string     `json:"box"`
	State   string     `json:"state"`
	Started time.Time  `json:"started"`
	Ended   *time.Time `json:"ended,omitempty"`
	Error   string     `json:"error,omitempty"`
}

func runRuns(cmd *cobra.Command, args []string) error {
	asJSON, err := wantJSON(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := backlogCtx(cmd.Context())
	defer cancel()
	q, err := backlogLocal().Load(ctx)
	if err != nil {
		return err
	}
	vms, err := newClient().List(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Listing boxes: %v (backlog runs going show ?, and runs outside the backlog are missing)\n", err)
		vms = nil
	}
	rows := allRuns(q, vms)
	if asJSON {
		var out []runJSON
		for _, r := range rows {
			out = append(out, runJSON{Item: r.item, Repo: r.repo, Kind: r.kind, Box: r.box, State: r.state, Started: r.started, Ended: r.ended, Error: r.err})
		}
		return printJSON(out)
	}
	if len(rows) == 0 {
		fmt.Fprintln(os.Stderr, `No runs yet: onctl claude --task "..." starts one, and so does onctl backlog dispatch for the backlog's tasks.`)
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ITEM\tREPO\tKIND\tBOX\tSTATE\tAGE")
	for _, r := range rows {
		_, _ = fmt.Fprintln(w, strings.Join(r.cells(), "\t"))
	}
	return w.Flush()
}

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
// elsewhere, the provider's running VMs that onctl claude started runs on,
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
	args := tuiChildArgs("claude", "--repo", repo, "--box", box, "--mux", "herdr")
	// Under --egress proxy the token stays on this host, for the proxy:
	// --github store would be refused.
	if os.Getenv(envTUIEgress) == "" {
		args = append(args, "--github", githubStore)
	}
	args = append(args, tuiAgentArgs()...)
	return append(args, "--detach", "--prompt", task+boxrun.PRInstruction)
}
