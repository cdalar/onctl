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

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/cobra"
)

// The Board: the tasks in ~/.onctl/board.json, nothing else. A task is a
// repository and what to do there; open attaches to the agent working
// on it, or starts one on a new box. The tui's Board (tuiboard.go) is the
// same file.

var boardRepo, boardState string

var boardCmd = &cobra.Command{
	Use:   "board",
	Short: "The tasks in ~/.onctl/board.json, and the agents working on them",
	Long: `The Board is a list of tasks in ~/.onctl/board.json: a repository and
what to do there each. onctl board open <id> takes you to the task's
agent: it attaches to the task's box when it's there, otherwise starts a
new box with the task as the agent's first message, writes the box into
the file and attaches. Detach and the agent keeps working.

A task is todo (no box yet), working (a box is on it) or done. The tui's
Board (:board) shows the same file.

  onctl board                                    # list the tasks
  onctl board add --repo owner/name "fix the flaky test"
  onctl board open 3                             # attach, or start and attach
  onctl board done 3`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error { return boardList("") },
}

var boardLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "List the tasks (--state todo|working|done keeps one state)",
	Args:  cobra.NoArgs,
	RunE:  func(cmd *cobra.Command, args []string) error { return boardList(boardState) },
}

var boardAddCmd = &cobra.Command{
	Use:   "add [--repo owner/name] <task...>",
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
		t, err := addBoardTask(repo, text)
		if err != nil {
			return err
		}
		fmt.Printf("Added #%d on %s. onctl board open %d starts it.\n", t.ID, t.Repo, t.ID)
		return nil
	},
}

var boardOpenCmd = &cobra.Command{
	Use:   "open <id>",
	Short: "Attach to the task's agent: continued on its box if that is paused or the agent stopped, else started on a new one",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := boardID(args[0])
		if err != nil {
			return err
		}
		t, err := boardTask(id)
		if err != nil {
			return err
		}
		runs, err := pollRuns()
		if err != nil {
			return fmt.Errorf("listing the agents' boxes: %w", err)
		}
		r := findRun(runs, t.Box)
		exists := r != nil
		if t.Box != "" && r == nil {
			if exists, err = boxExists(t.Box); err != nil {
				return fmt.Errorf("listing the boxes: %w", err)
			}
		}
		how := howToOpen(t.Box, r, exists)
		if how == openAttach {
			c, done, err := attachCommand(*r, os.Stderr)
			if err != nil {
				return err
			}
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
			_ = c.Run() // leaving the multiplexer ends ssh with its status
			done()
			return nil
		}
		box := t.Box
		agentArgs := func() []string { return sessionArgs(t.Repo, box, t.Task) }
		switch how {
		case openStart:
			fmt.Printf("Starting #%d's agent on %s (LLM: %s).\n", t.ID, box, currentLLM())
		case openContinue:
			agentArgs = func() []string { return continueArgs(t.Repo, box) }
			fmt.Printf("Continuing #%d on %s (LLM: %s).\n", t.ID, box, currentLLM())
		default:
			taken := map[string]bool{}
			for _, r := range runs {
				taken[r.Box] = true
			}
			if box, err = newTaskBox(t.Repo, t.Task, func(s string) bool { return taken[s] }); err != nil {
				return err
			}
			if err := startingTask(t.ID, box); err != nil {
				return err
			}
			fmt.Printf("Starting #%d on a new box, %s (LLM: %s).\n", t.ID, box, currentLLM())
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		c := exec.Command(exe, agentArgs()...)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		runErr := c.Run()
		if reverted, err := taskStartEnded(t.ID, box); err != nil {
			return err
		} else if reverted {
			return fmt.Errorf("#%d didn't start (%v); it's todo again", t.ID, runErr)
		}
		return nil
	},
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
	boardLsCmd.Flags().StringVar(&boardState, "state", "", "only the tasks in this state: todo, working or done")
	boardCmd.AddCommand(boardLsCmd, boardAddCmd, boardOpenCmd, boardDoneCmd)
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
func addBoardTask(repo, text string) (*board.Task, error) {
	if _, err := loadBoard(); err != nil { // the older tasks first, so ids follow theirs
		return nil, err
	}
	var t *board.Task
	err := board.Update(boardPath(), func(f *board.File) error {
		t = f.Add(repo, text, time.Now())
		return nil
	})
	return t, err
}

// boardList prints the tasks, only those in state when it isn't empty.
func boardList(state string) error {
	switch board.State(state) {
	case "", board.Todo, board.Working, board.Done:
	default:
		return fmt.Errorf("--state %q: want todo, working or done", state)
	}
	f, err := loadBoard()
	if err != nil {
		return err
	}
	var tasks []*board.Task
	for _, t := range f.Tasks {
		if state == "" || string(t.State) == state {
			tasks = append(tasks, t)
		}
	}
	if len(f.Tasks) > 0 && len(tasks) == 0 {
		fmt.Printf("No %s tasks on the Board.\n", state)
		return nil
	}
	if len(f.Tasks) == 0 {
		fmt.Println("The Board is empty. onctl board add --repo owner/name \"...\" adds a task.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tTASK\tREPO\tSTATE\tBOX\tPR")
	for _, t := range tasks {
		_, _ = fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\n", t.ID, truncateLine(boardTitle(t), boardTaskWidth),
			repoLabel(t.Repo), t.State, orDash(t.Box), orDash(prLabel(t.PR)))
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
	return board.Change(boardPath(), id, func(t *board.Task) { t.State, t.Box = board.Working, box })
}

// taskStartEnded is called once `onctl agent` returned on task id's new
// box: when the box never got made, the task is todo again, with no box,
// and reverted says so. A box that is there keeps the task working:
// detaching, or a dropped connection, ends `onctl agent` too.
func taskStartEnded(id int, box string) (reverted bool, err error) {
	runs, err := pollRuns()
	if err != nil || findRun(runs, box) != nil {
		return false, nil // can't tell: leave it working, open tries it again
	}
	if there, err := boxExists(box); err != nil || there {
		return false, nil // there, but not answering: its session isn't lost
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
				t.State, t.Box = board.Working, it.Runs[n-1].Box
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
