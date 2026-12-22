package cmd

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/util/duration"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
)

var lsWorkspaces bool

var claudeLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "List every live session",
	Long: `Lists every live session -- an agent working on a box, which onctl
agent attaches you to -- one row each: its repository, its box, the
Board task it is on (#14, or - for none), what its agent is doing, and
how long ago its box was made. Working ones come first, then the newest.
This is the Board's list of sessions, so the two never disagree.

--workspaces lists this project's workspaces instead: the main checkout
and each --workspace worktree on the project's box (with its branch,
whether a session is going there, and when it last showed activity -- or,
in herdr, what it's doing), plus the boxes of --own-box workspaces.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if lsWorkspaces {
			return claudeList(cmd.Context())
		}
		return agentList(cmd)
	},
}

func init() {
	claudeLsCmd.Flags().BoolVar(&lsWorkspaces, "workspaces", false, "list this project's workspaces instead")
	addOutputFlag(claudeLsCmd)
	claudeCmd.AddCommand(claudeLsCmd)
}

// session is a row of onctl agent ls.
type session struct {
	Repo    string    `json:"repo"`
	Box     string    `json:"box"`
	Task    int       `json:"task,omitempty"`
	State   string    `json:"state"`
	Started time.Time `json:"started,omitzero"`
	PR      string    `json:"pr,omitempty"`
	Error   string    `json:"error,omitempty"`
	working bool
}

func (s session) cells() []string {
	repo, task, age := s.Repo, "-", "-"
	if repo == "" {
		repo = "-"
	}
	if s.Task != 0 {
		task = "#" + strconv.Itoa(s.Task)
	}
	if !s.Started.IsZero() {
		age = duration.HumanDuration(time.Since(s.Started))
	}
	return []string{repo, s.Box, task, s.State, age}
}

// sessions are agent ls' rows: runs, each with the Board's task on its
// box (from tasks); working first (not waiting for you, no error), then
// the newest.
func sessions(runs []boxrun.Run, tasks []*board.Task) []session {
	byBox := map[string]*board.Task{}
	for _, t := range tasks {
		if t.Box != "" && t.State == board.Working {
			byBox[t.Box] = t
		}
	}
	out := make([]session, 0, len(runs))
	for _, r := range runs {
		s := session{Repo: r.Repo, Box: r.Box, State: r.Status, Started: r.Started, PR: r.PR, Error: r.Err, working: r.Err == "" && !r.Waiting() && !r.Down()}
		switch {
		case s.State != "":
		case r.Err != "":
			s.State = "error"
		default:
			s.State = "?"
		}
		if t := byBox[r.Box]; t != nil {
			s.Task = t.ID
			if s.Repo == "" {
				s.Repo = t.Repo
			}
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.working != b.working {
			return a.working
		}
		if !a.Started.Equal(b.Started) {
			return a.Started.After(b.Started)
		}
		return a.Box < b.Box
	})
	return out
}

func agentList(cmd *cobra.Command) error {
	asJSON, err := wantJSON(cmd)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(cmd.Context(), time.Minute)
	defer cancel()
	runs, err := runsSource().List(ctx)
	if err != nil {
		return err
	}
	var tasks []*board.Task
	if f, err := loadBoard(); err != nil {
		fmt.Fprintf(os.Stderr, "Reading the Board's tasks: %v (TASK shows -)\n", err)
	} else {
		tasks = f.Tasks
	}
	rows := sessions(runs, tasks)
	if asJSON {
		return printJSON(rows)
	}
	if len(rows) == 0 {
		fmt.Fprintln(os.Stderr, "No sessions: onctl agent --repo owner/name starts one.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "REPO\tBOX\tTASK\tSTATE\tAGE")
	for _, r := range rows {
		_, _ = fmt.Fprintln(w, strings.Join(r.cells(), "\t"))
	}
	return w.Flush()
}

func claudeList(ctx context.Context) error {
	dir, err := projectDir()
	if err != nil {
		return err
	}
	main := claudeBox
	if main == "" {
		main = boxrun.BoxName(dir)
	}
	vms, err := listClaudeVMs(ctx)
	if err != nil {
		return err
	}

	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "WORKSPACE\tBRANCH\tRUN\tACTIVE\tBOX")
	// The project's box first, then the --own-box workspaces' boxes.
	sort.SliceStable(vms, func(i, j int) bool { return vms[i].name == main && vms[j].name != main })
	rows := 0
	for _, vm := range vms {
		switch {
		case vm.name == main && vm.state == "running":
			n, err := listBoxWorkspaces(ctx, tw, dir)
			if err != nil {
				return err
			}
			rows += n
		case vm.name == main:
			_, _ = fmt.Fprintf(tw, "(all)\t-\t-\t-\t%s (%s)\n", vm.name, vm.state)
			rows++
		case strings.HasPrefix(vm.name, main+"-"):
			_, _ = fmt.Fprintf(tw, "%s\t-\t-\t-\t%s (own box, %s)\n", strings.TrimPrefix(vm.name, main+"-"), vm.name, vm.state)
			rows++
		}
	}
	if rows == 0 {
		fmt.Fprintf(os.Stderr, "No workspaces for %s -- start one with onctl agent.\n", dir)
		return nil
	}
	return tw.Flush()
}

// listBoxWorkspaces writes a row per workspace on the project's
// (running) box.
func listBoxWorkspaces(ctx context.Context, tw *tabwriter.Writer, dir string) (int, error) {
	t, err := openClaudeBox(ctx)
	if err != nil {
		return 0, err
	}
	defer t.Box.Close()
	if t.NeedsCopy {
		return 0, nil
	}
	out, err := t.Box.Output(ctx, "git -C "+shellQuote(dir)+" worktree list --porcelain 2>/dev/null; echo '--sessions--'; "+mux.List())
	if err != nil {
		return 0, err
	}
	porcelain, sessions, _ := strings.Cut(string(out), "--sessions--")
	branches := boxrun.WorktreeBranches(porcelain)
	activity := mux.ParseList(sessions)
	worktrees := boxrun.ParseWorktrees(porcelain, dir)
	sort.SliceStable(worktrees, func(i, j int) bool { return worktrees[i].Name < worktrees[j].Name })
	for _, w := range worktrees {
		s := boxrun.NewWorkspace(dir, w.Name)
		name := w.Name
		if name == "" {
			name = "(main)"
		}
		state, active := "stopped", "-"
		if a, ok := activity[s.Session]; ok {
			state, active = "running", a
		}
		branch := branches[w.Dir]
		if branch == "" {
			branch = "-"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", name, branch, state, active, t.Name)
	}
	return len(worktrees), nil
}
