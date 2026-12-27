package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/cobra"
)

// The Board: the tasks in ~/.onctl/board.json, nothing else. A task is a
// repository and what to do there; open attaches to the agent working
// on it, or starts one on a new box. The tui's Board (tuiboard.go) is the
// same file.

var boardRepo, boardHarness, boardImage string

var boardCmd = &cobra.Command{
	Use:   "board",
	Short: "The tasks in ~/.onctl/board.json, and the agents working on them",
	Long: `The Board is a list of tasks in ~/.onctl/board.json: a repository and
what to do there each. onctl board start <id> starts the task's agent
on a new box, with the task as its first message, and writes the box into
the file; the agent works without you. onctl board open <id> attaches to
it, starting it first when it isn't running. Detach and it keeps working.

A task is todo (no box yet), doing (a box is on it) or done. The tui's
Board (:board) shows the same file.

  onctl board                                    # list the tasks
  onctl board add --repo owner/name "fix the flaky test"
  onctl board start 3                            # start its agent, don't attach
  onctl board open 3                             # attach (started first if need be)
  onctl board restart 3                          # from the beginning, on a new box
  onctl board done 3`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error { return boardList() },
}

var boardLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "List the tasks",
	Args:  cobra.NoArgs,
	RunE:  func(cmd *cobra.Command, args []string) error { return boardList() },
}

var boardAddCmd = &cobra.Command{
	Use:   "add [--repo owner/name] [--harness name] <task...>",
	Short: "Add a task (- reads it from stdin)",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		text := strings.TrimSpace(strings.Join(args, " "))
		if text == "-" {
			data, err := readLimited(os.Stdin, 1<<20)
			if err != nil {
				return err
			}
			text = strings.TrimSpace(data)
		}
		if text == "" {
			return errors.New("an empty task")
		}
		repo := boardRepo
		if repo == "" {
			dir, err := projectDir()
			if err != nil {
				return err
			}
			if repo = boxrun.GitHubRepo(dir); repo == "" {
				return fmt.Errorf("--repo owner/name: %s has no GitHub origin", dir)
			}
		}
		repo, err := boxrun.ParseRepo(repo)
		if err != nil {
			return err
		}
		t, err := addBoardTask(repo, text, boardHarness)
		if err != nil {
			return err
		}
		fmt.Printf("Added #%d on %s. onctl board start %d starts it.\n", t.ID, t.Repo, t.ID)
		return nil
	},
}

var boardStartCmd = &cobra.Command{
	Use:   "start <id>",
	Short: "Start the task's agent without attaching: on a new box, or continued on its own",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		t, r, how, runs, err := boardOpening(args[0])
		if err != nil {
			return err
		}
		if how == openAttach {
			fmt.Printf("#%d's agent is running on %s (%s). onctl board open %d attaches.\n", t.ID, t.Box, r.Status, t.ID)
			return nil
		}
		if _, err := startBoardTask(t, how, runs, false); err != nil {
			return err
		}
		fmt.Printf("onctl board open %d attaches.\n", t.ID)
		return nil
	},
}

var boardOpenCmd = &cobra.Command{
	Use:   "open <id>",
	Short: "Attach to the task's agent, starting it first when it isn't running",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		t, r, how, runs, err := boardOpening(args[0])
		if err != nil {
			return err
		}
		if how == openContinue {
			// Coming back to a conversation: started again and attached.
			_, err := startBoardTask(t, how, runs, true)
			return err
		}
		if how != openAttach {
			box, err := startBoardTask(t, how, runs, false)
			if err != nil {
				return err
			}
			if runs, err = pollRuns(); err != nil {
				return fmt.Errorf("listing the agents' boxes: %w", err)
			}
			if r = findRun(runs, box); r == nil || r.Down() {
				return fmt.Errorf("#%d is started on %s, which doesn't answer yet: onctl board open %d tries again", t.ID, box, t.ID)
			}
		}
		c, done, err := attachCommand(*r, os.Stderr)
		if err != nil {
			return err
		}
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		_ = c.Run() // leaving the multiplexer ends ssh with its status
		done()
		return nil
	},
}

// boardOpening is the task arg names, the run on its box (nil for none)
// and what opening it does (howToOpen), with the runs it was told from.
func boardOpening(arg string) (t *board.Task, r *boxrun.Run, how taskOpening, runs []boxrun.Run, err error) {
	id, err := boardID(arg)
	if err != nil {
		return nil, nil, 0, nil, err
	}
	if t, err = boardTask(id); err != nil {
		return nil, nil, 0, nil, err
	}
	if runs, err = pollRuns(); err != nil {
		return nil, nil, 0, nil, fmt.Errorf("listing the agents' boxes: %w", err)
	}
	r = findRun(runs, t.Box)
	exists := r != nil
	if t.Box != "" && r == nil {
		if exists, err = boxExists(t.Box); err != nil {
			return nil, nil, 0, nil, fmt.Errorf("listing the boxes: %w", err)
		}
	}
	return t, r, howToOpen(t.Box, r, exists), runs, nil
}

// startBoardTask starts the agent of a task that has none running, as
// `onctl agent` on its box: a new one, written into the file first, with
// the task as the first message; its own, where the agent never started;
// or its conversation continued (openContinue), attached to when attach
// says so. It returns the box.
func startBoardTask(t *board.Task, how taskOpening, runs []boxrun.Run, attach bool) (string, error) {
	box := t.Box
	agentArgs := func() []string { return sessionArgs(t.Repo, box, t.Task, t.Harness, imageArgs(boardImage)...) }
	switch how {
	case openStart:
		fmt.Printf("Starting #%d's agent on %s (LLM: %s).\n", t.ID, box, currentLLM())
	case openContinue:
		agentArgs = func() []string {
			if attach {
				return continueArgs(t.Repo, box)
			}
			return append(continueArgs(t.Repo, box), "--detach")
		}
		fmt.Printf("Continuing #%d on %s (LLM: %s).\n", t.ID, box, currentLLM())
	default:
		taken := map[string]bool{}
		for _, r := range runs {
			taken[r.Box] = true
		}
		var err error
		if box, err = newTaskBox(t.Repo, t.Task, func(s string) bool { return taken[s] }); err != nil {
			return "", err
		}
		if err := startingTask(t.ID, box); err != nil {
			return "", err
		}
		fmt.Printf("Starting #%d on a new box, %s (LLM: %s).\n", t.ID, box, currentLLM())
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	c := exec.Command(exe, agentArgs()...)
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	runErr := c.Run()
	if reverted, err := taskStartEnded(t.ID, box); err != nil {
		return "", err
	} else if reverted {
		return "", fmt.Errorf("#%d didn't start (%v); it's todo again", t.ID, runErr)
	}
	if runErr != nil && !attach {
		return "", fmt.Errorf("#%d's agent didn't start on %s (%v): onctl board start %d tries again", t.ID, box, runErr, t.ID)
	}
	return box, nil
}

var boardRestartCmd = &cobra.Command{
	Use:   "restart <id>",
	Short: "Start the task again from the beginning: on a new box, with the agent and LLM Settings has now",
	Long: `Start the task again from the beginning, on a new box, with the task as
the agent's first message. The agent and the LLM are the ones Settings has
now, so this is how a task started on one is given to another: change
Settings' Agent and LLM, then restart the task.

The box the task was on stays, with what its agent did there: onctl
destroy deletes it.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := boardID(args[0])
		if err != nil {
			return err
		}
		old, err := restartingTask(id)
		if err != nil {
			return err
		}
		if old != "" {
			fmt.Printf("#%d is off %s, which stays: onctl destroy %s deletes it.\n", id, old, old)
		}
		t, _, how, runs, err := boardOpening(args[0])
		if err != nil {
			return err
		}
		if _, err := startBoardTask(t, how, runs, false); err != nil {
			return err
		}
		fmt.Printf("onctl board open %d attaches.\n", t.ID)
		return nil
	},
}

// restartingTask takes task id off its box, which it returns: todo again,
// with no box, pull request or session title, as when it was added, so
// starting it makes a new box. The box itself stays.
func restartingTask(id int) (old string, err error) {
	err = board.Change(boardPath(), id, func(t *board.Task) {
		old = t.Box
		t.State, t.Box, t.PR, t.Session = board.Todo, "", "", ""
	})
	return old, err
}

var boardDoneCmd = &cobra.Command{
	Use:   "done <id>",
	Short: "Mark a task done (its box stays: onctl destroy deletes it)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := boardID(args[0])
		if err != nil {
			return err
		}
		if err := board.Change(boardPath(), id, func(t *board.Task) { t.State = board.Done }); err != nil {
			return err
		}
		fmt.Printf("#%d is done.\n", id)
		return nil
	},
}

func init() {
	boardAddCmd.Flags().StringVar(&boardRepo, "repo", "", "the task's repository: owner/name, or an Azure DevOps repository's URL (default: this directory's GitHub origin)")
	boardAddCmd.Flags().StringVar(&boardHarness, "harness", "", "the harness for the task's agent: a name (pr-only, pr-merge, ...), a directory, or none (default: Harness in the tui's Settings, else pr-only)")
	for _, c := range []*cobra.Command{boardStartCmd, boardOpenCmd, boardRestartCmd} {
		c.Flags().StringVar(&boardImage, "image", "", "the image a new box for the task is made from (default: Default image in the tui's Settings, else the provider's)")
	}
	boardCmd.AddCommand(boardLsCmd, boardAddCmd, boardStartCmd, boardOpenCmd, boardRestartCmd, boardDoneCmd)
	rootCmd.AddCommand(boardCmd)
}

// boardPath is board.json; a variable so tests use their own.
var boardPath = func() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, boxrun.CLI.Dir, "board.json")
}

// loadBoard reads the Board. The first time, with no board.json yet, the
// open tasks of the older backlog files are copied in, so none are lost.
func loadBoard() (*board.File, error) {
	path := boardPath()
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err := importBacklogs(path, filepath.Dir(path)); err != nil {
			return nil, fmt.Errorf("copying the backlog's tasks to the Board: %w", err)
		}
	}
	return board.Load(path)
}

// boardTask is task id, from loadBoard.
func boardTask(id int) (*board.Task, error) {
	f, err := loadBoard()
	if err != nil {
		return nil, err
	}
	t := f.Get(id)
	if t == nil {
		return nil, fmt.Errorf("no task #%d on the Board (onctl board lists them)", id)
	}
	return t, nil
}

func boardID(s string) (int, error) {
	id, err := strconv.Atoi(strings.TrimPrefix(s, "#"))
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%q isn't a task's number", s)
	}
	return id, nil
}

// addBoardTask adds text on repo to the Board.
func addBoardTask(repo, text, rules string) (*board.Task, error) {
	if _, err := loadBoard(); err != nil { // the older tasks first, so ids follow theirs
		return nil, err
	}
	var t *board.Task
	err := board.Update(boardPath(), func(f *board.File) error {
		t = f.Add(repo, text, time.Now())
		t.Harness = strings.TrimSpace(rules)
		return nil
	})
	return t, err
}

func boardList() error {
	f, err := loadBoard()
	if err != nil {
		return err
	}
	if len(f.Tasks) == 0 {
		fmt.Println("The Board is empty. onctl board add --repo owner/name \"...\" adds a task.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tTASK\tREPO\tSTATE\tBOX\tPR\tHARNESS")
	for _, t := range f.Tasks {
		_, _ = fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, truncateLine(boardTitle(t), boardTaskWidth),
			repoLabel(t.Repo), t.State, orDash(t.Box), orDash(prLabel(t.PR)), orDash(t.Harness))
	}
	return w.Flush()
}

// prLabel is a pull request's URL as #N, the URL itself when it has no
// number at the end.
func prLabel(url string) string {
	if n := prOf(url); n != 0 {
		return "#" + strconv.Itoa(n)
	}
	return url
}

func findRun(runs []boxrun.Run, box string) *boxrun.Run {
	for i := range runs {
		if runs[i].Box == box {
			return &runs[i]
		}
	}
	return nil
}

// newTaskBox names a new box for a task on repo, one taken doesn't have,
// and remembers it is repo's.
func newTaskBox(repo, text string, taken func(string) bool) (string, error) {
	n, err := generateName(repoBoxPrefix(repo), text, taken)
	if err != nil {
		return "", err
	}
	box := n.box()
	if err := boxrun.AddToRegistry(box, repo); err != nil {
		return "", fmt.Errorf("remembering %s: %w", box, err)
	}
	return box, nil
}

// startingTask writes on task id that box works on it, before the box
// is made: it is what a second open finds.
func startingTask(id int, box string) error {
	return board.Change(boardPath(), id, func(t *board.Task) { t.State, t.Box = board.Doing, box })
}

// taskStartEnded is called once `onctl agent` returned on task id's new
// box: when the box never got made, the task is todo again, with no box,
// and reverted says so. A box that is there keeps the task working:
// detaching, or a dropped connection, ends `onctl agent` too. The provider
// is asked, not the boxes: the Board polls those as `onctl agent` returns,
// and a second poll beside it has two ssh open each box's shared
// connection at once.
func taskStartEnded(id int, box string) (reverted bool, err error) {
	if there, err := boxExists(box); err != nil || there {
		return false, nil // there, or can't tell: leave it working, open tries it again
	}
	err = board.Change(boardPath(), id, func(t *board.Task) {
		if t.Box == box {
			t.State, t.Box, reverted = board.Todo, "", true
		}
	})
	return reverted, err
}

// importBacklogs copies the open tasks of the backlog files under dir
// (backlog.json, and each project's under projects/) into a new Board at
// path. Their numbers change: two files may have used the same ones.
func importBacklogs(path, dir string) error {
	files := []string{filepath.Join(dir, "backlog.json")}
	_ = filepath.WalkDir(filepath.Join(dir, "projects"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == "backlog.json" {
			files = append(files, p)
		}
		return nil
	})
	type oldRun struct {
		Box   string     `json:"box"`
		Ended *time.Time `json:"ended"`
	}
	type oldItem struct {
		ID      int       `json:"id"`
		Repo    string    `json:"repo"`
		Goal    string    `json:"goal"`
		State   string    `json:"state"`
		PR      int       `json:"pr"`
		Runs    []oldRun  `json:"runs"`
		Created time.Time `json:"created"`
	}
	var items []oldItem
	for _, p := range files {
		data, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		var old struct {
			Items []oldItem `json:"items"`
		}
		if err := json.Unmarshal(data, &old); err != nil {
			return fmt.Errorf("reading %s: %w", p, err)
		}
		for _, it := range old.Items {
			if it.State != "done" && it.State != "cancelled" {
				items = append(items, it)
			}
		}
	}
	if len(items) == 0 {
		return nil
	}
	return board.Update(path, func(f *board.File) error {
		for _, it := range items {
			created := it.Created
			if created.IsZero() {
				created = time.Now()
			}
			t := f.Add(it.Repo, it.Goal, created)
			if n := len(it.Runs); n > 0 && it.Runs[n-1].Ended == nil && it.Runs[n-1].Box != "" {
				t.State, t.Box = board.Doing, it.Runs[n-1].Box
			}
			if it.PR != 0 {
				if boxrun.IsAzureDevOps(it.Repo) {
					t.PR = fmt.Sprintf("%s/pullrequest/%d", it.Repo, it.PR)
				} else {
					t.PR = fmt.Sprintf("https://github.com/%s/pull/%d", it.Repo, it.PR)
				}
			}
		}
		return nil
	})
}

// readLimited reads r to its end, refusing more than max bytes.
func readLimited(r io.Reader, max int64) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > max {
		return "", fmt.Errorf("a task over %d bytes", max)
	}
	return string(data), nil
}

// truncateLine flattens s to one line of at most n runes.
func truncateLine(s string, n int) string {
	s = strings.Join(strings.Fields(plain(s)), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// plain is s without control characters, tabs and newlines aside: a
// task's text may not drive the terminal.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\t' && r != '\n' {
			return -1
		}
		return r
	}, s)
}
