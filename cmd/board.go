package cmd

import (
	"context"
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
	"github.com/spf13/viper"
)

// The Board: the tasks in ~/.onctl/board.json, nothing else. A task is a
// repository and what to do there; open attaches to the agent working
// on it, or starts one on a new box. The tui's Board (tuiboard.go) is the
// same file.

var boardRepo, boardHarness, boardImage, boardState string

// board restart's flags: what the task's new attempt runs on.
var boardAgent, boardLLM, boardModel, boardSize string

var boardCmd = &cobra.Command{
	Use:   "board",
	Short: "The tasks in ~/.onctl/board.json, and the agents working on them",
	Long: `The Board is a list of tasks in ~/.onctl/board.json: a repository and
what to do there each. onctl board start <id> starts the task's agent
on a new box, with the task as its first message, and writes the box into
the file; the agent works without you. onctl board open <id> attaches to
it, starting it first when it isn't running. Detach and it keeps working.

A task is todo (no box yet), active (a box is on it) or done. The tui's
Board (:board) shows the same file.

  onctl board                                    # list the tasks
  onctl board add --repo owner/name "fix the flaky test"
  onctl board start 3                            # start its agent, don't attach
  onctl board open 3                             # attach (started first if need be)
  onctl board restart 3                          # from the beginning, on a new box
  onctl board done 3`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error { return boardList("") },
}

var boardLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "List the tasks (--state todo|active|done keeps one state)",
	Args:  cobra.NoArgs,
	RunE:  func(cmd *cobra.Command, args []string) error { return boardList(boardState) },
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
	Short: "Start the task's agent without attaching: on a new box, or continued on its own (a done task is active again)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		t, r, how, runs, err := boardOpening(args[0])
		if err != nil {
			return err
		}
		if t.State == board.Done && how != openNewBox {
			if err := reopenTask(t); err != nil {
				return err
			}
			fmt.Printf("#%d is active again: %s stays.\n", t.ID, t.Box)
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
		c, done, err := attachCommand(context.Background(), *r, os.Stderr)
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

// reopenTask makes done task t active again, on the box it has, which is
// then kept: nothing deletes the box of an active task.
func reopenTask(t *board.Task) error {
	now := time.Now()
	t.Reopen(now)
	return board.Change(boardPath(), t.ID, func(t *board.Task) { t.Reopen(now) })
}

// startBoardTask starts the agent of a task that has none running, as
// `onctl agent` on its box: a new one, written into the file first, with
// the task as the first message; its own, where the agent never started;
// or its conversation continued (openContinue), attached to when attach
// says so. It returns the box.
func startBoardTask(t *board.Task, how taskOpening, runs []boxrun.Run, attach bool) (string, error) {
	box := t.Box
	agentArgs := func() []string {
		return append(sessionArgs(t.Repo, box, t.Task, t.Harness, append(imageArgs(boardImage), sizeArgs(boardSize)...)...), taskArgs(*t)...)
	}
	switch how {
	case openStart:
		fmt.Printf("Starting #%d's agent on %s (LLM: %s).\n", t.ID, box, taskLLM(*t))
	case openContinue:
		agentArgs = func() []string {
			if attach {
				return append(continueArgs(t.Repo, box, t.Harness), taskArgs(*t)...)
			}
			return append(append(continueArgs(t.Repo, box, t.Harness), "--detach"), taskArgs(*t)...)
		}
		fmt.Printf("Continuing #%d on %s (LLM: %s).\n", t.ID, box, taskLLM(*t))
	default:
		taken := map[string]bool{}
		for _, r := range runs {
			taken[r.Box] = true
		}
		var err error
		if box, err = newTaskBox(t.Repo, t.Task, func(s string) bool { return taken[s] }); err != nil {
			return "", err
		}
		if err := startingTask(t.ID, t.Box, box); err != nil {
			return "", err
		}
		fmt.Printf("Starting #%d on a new box, %s (LLM: %s).\n", t.ID, box, taskLLM(*t))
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
	Short: "Start the task again from the beginning: on a new box, with an agent and LLM of its own if you say so",
	Long: `Start the task again from the beginning, on a new box, with the task as
the agent's first message. This is how a task started on one agent or model
is given to another:

  onctl board restart 3 --agent claude-code --llm anthropic --model opus
  onctl board restart 3 --agent opencode --llm http://10.0.0.5:8080/v1
  onctl board restart 3 --size large --image claude-agent-go

Each flag left out takes what Settings has now. The agent, LLM and model
are written into the task, which keeps them when it is continued later,
whatever Settings say then.

The box the task was on is deleted first, with whatever on it isn't
pushed.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := boardID(args[0])
		if err != nil {
			return err
		}
		p := restartFlags(cmd)
		// Listed before the task is todo: an open tui starts a todo task by
		// itself (tuiautostart.go), so nothing slow may come between.
		runs, err := pollRuns()
		if err != nil {
			return fmt.Errorf("listing the agents' boxes: %w", err)
		}
		if err := deleteRestartedBox(id, p, func(name string) error { return boxClient().Destroy(name) }); err != nil {
			return err
		}
		if _, err := restartingTask(id, p); err != nil {
			return err
		}
		boardSize = p.size
		t, err := boardTask(id)
		if err != nil {
			return err
		}
		t.Box = "" // one it has got by now isn't ours: startingTask refuses
		if _, err := startBoardTask(t, openNewBox, runs, false); err != nil {
			return err
		}
		fmt.Printf("onctl board open %d attaches.\n", t.ID)
		return nil
	},
}

// deleteRestartedBox deletes, with destroy, the box task id is on, for a
// restart with p. A pick that can't run deletes nothing, and a box that
// is gone already needs nothing.
func deleteRestartedBox(id int, p restartPick, destroy func(name string) error) error {
	if err := p.check(); err != nil {
		return err
	}
	t, err := boardTask(id)
	if err != nil || t.Box == "" {
		return err
	}
	there, err := boxExists(t.Box)
	if err != nil {
		return fmt.Errorf("listing the boxes: %w", err)
	}
	if !there {
		return nil
	}
	fmt.Printf("Deleting %s, the box #%d was on.\n", t.Box, id)
	if err := destroy(t.Box); err != nil {
		return fmt.Errorf("deleting %s: %w; #%d stays on it", t.Box, err, id)
	}
	return nil
}

// restartPick is what a task started again runs on: its agent, LLM and
// model, written into the task, and the size and image of its new box
// ("" for the default of each). llm is the server's URL, "" or
// board.Anthropic for Anthropic's API.
type restartPick struct{ agent, llm, model, size, image string }

// restartFlags is what board restart's flags pick: Settings', with each
// flag that was given in its place. Another LLM leaves Settings' model
// behind, which is its own LLM's.
func restartFlags(cmd *cobra.Command) restartPick {
	p := settingsPick()
	given := func(flag string) bool { return cmd.Flags().Changed(flag) }
	if given("llm") {
		p.llm, p.model = boardLLM, ""
	}
	if given("agent") {
		p.agent = boardAgent
	}
	if given("model") {
		p.model = boardModel
	}
	if given("size") {
		p.size = boardSize
	}
	return p
}

// settingsPick is what Settings has now: what a restart takes where
// nothing else is picked.
func settingsPick() restartPick {
	file := agentFileSettings()
	p := restartPick{agent: currentAgent(), size: strings.TrimSpace(file["size"]), image: agentImageSetting()}
	if p.llm, _ = findAgentSetting("llmBaseURL").value(file); llmPickedAnthropic(file) {
		p.llm = "" // the server is kept, not used
	}
	if p.llm != "" {
		p.model, _ = findAgentSetting("llmModel").value(file)
	} else if p.model = strings.TrimSpace(os.Getenv(envClaudeModel)); p.model == "" {
		p.model = strings.TrimSpace(viper.GetString("claude.model"))
	}
	return p
}

// check tidies p and says what is wrong with it.
func (p *restartPick) check() error {
	p.agent, p.llm, p.model = strings.TrimSpace(p.agent), strings.TrimSpace(p.llm), strings.TrimSpace(p.model)
	p.size, p.image = strings.TrimSpace(p.size), strings.TrimSpace(p.image)
	if strings.EqualFold(p.llm, board.Anthropic) {
		p.llm = ""
	}
	switch {
	case p.agent != agentClaude && p.agent != agentOpenCode:
		return fmt.Errorf("the agent is %s or %s, not %q", agentClaude, agentOpenCode, p.agent)
	case p.agent == agentOpenCode && p.llm == "":
		return fmt.Errorf("%s needs an LLM server: its URL, http://host:port", agentOpenCode)
	}
	return nil
}

// restartingTask takes task id off its box, which it returns: todo again,
// with no box, pull request or session title, as when it was added, so
// starting it makes a new box -- and with p's agent, LLM and model as its
// own from here on. Deleting the box is the caller's.
func restartingTask(id int, p restartPick) (old string, err error) {
	if err := p.check(); err != nil {
		return "", err
	}
	err = board.Change(boardPath(), id, func(t *board.Task) {
		old = t.Box
		t.State, t.Box, t.PR, t.Session = board.Todo, "", "", ""
		p.onto(t)
	})
	return old, err
}

// onto writes p's agent, LLM and model into t.
func (p restartPick) onto(t *board.Task) {
	t.Agent, t.LLM, t.Model = p.agent, p.llm, p.model
	if t.LLM == "" {
		t.LLM = board.Anthropic
	}
}

// taskArgs is `onctl agent`'s flags for the agent, LLM and model that are
// t's own; none for a task that leaves them to Settings. They come after
// Settings' on the command line, where the last one given counts. An
// empty --llm-base-url is Anthropic's API even when Settings name a
// server.
func taskArgs(t board.Task) []string {
	var args []string
	if t.Agent != "" {
		args = append(args, "--agent="+t.Agent)
	}
	switch t.LLM {
	case "":
	case board.Anthropic:
		args = append(args, "--llm-base-url=", "--llm-model=")
		if t.Model != "" {
			args = append(args, "--model="+t.Model)
		}
	default:
		args = append(args, "--llm-base-url="+t.LLM, "--llm-model="+t.Model)
	}
	return args
}

// taskLLM is the model t's agent talks to, as currentLLM says Settings':
// the task's own where it has one.
func taskLLM(t board.Task) string {
	switch {
	case t.LLM == "":
		return currentLLM()
	case t.LLM == board.Anthropic && t.Model != "":
		return "Anthropic, " + t.Model
	case t.LLM == board.Anthropic:
		return "Anthropic"
	case t.Model != "":
		return t.Model + " at " + t.LLM
	}
	return t.LLM
}

// sizeArgs is `onctl agent`'s flags for a new box of size; none for "",
// the default.
func sizeArgs(size string) []string {
	if size == "" {
		return nil
	}
	return []string{"--size", size}
}

var boardDoneCmd = &cobra.Command{
	Use:   "done <id>",
	Short: "Mark a task done (its box is deleted, at once when all its work is pushed and 30 minutes later otherwise; its conversation is kept)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		id, err := boardID(args[0])
		if err != nil {
			return err
		}
		if err := board.Change(boardPath(), id, func(t *board.Task) { t.Finish(time.Now()) }); err != nil {
			return err
		}
		fmt.Printf("#%d is done.\n", id)
		return nil
	},
}

func init() {
	boardAddCmd.Flags().StringVar(&boardRepo, "repo", "", "the task's repository: owner/name, or an Azure DevOps repository's URL (default: this directory's GitHub origin)")
	boardLsCmd.Flags().StringVar(&boardState, "state", "", "only the tasks in this state: todo, active or done")
	boardAddCmd.Flags().StringVar(&boardHarness, "harness", "", "the harness for the task's agent: a name (pr-only, pr-merge, ...), a directory, or none (default: Harness in the tui's Settings, else pr-only)")
	for _, c := range []*cobra.Command{boardStartCmd, boardOpenCmd, boardRestartCmd} {
		c.Flags().StringVar(&boardImage, "image", "", "the image a new box for the task is made from (default: Default image in the tui's Settings, else the provider's)")
	}
	boardRestartCmd.Flags().StringVar(&boardAgent, "agent", "", "the coding agent for the task from here on: "+agentClaude+" or "+agentOpenCode+" (default: Settings' Agent)")
	boardRestartCmd.Flags().StringVar(&boardLLM, "llm", "", "the task's LLM from here on: your LLM server's URL (http://host:port), or anthropic for Anthropic's API (default: Settings' LLM server)")
	boardRestartCmd.Flags().StringVar(&boardModel, "model", "", "the model: the LLM server's, or with anthropic Claude's (opus, sonnet, a full name) (default: Settings')")
	boardRestartCmd.Flags().StringVar(&boardSize, "size", "", "the size of the new box (default: Settings' Box size, else the provider's)")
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

// boardList prints the tasks, only those in state when it isn't empty.
func boardList(state string) error {
	switch board.State(state) {
	case "", board.Todo, board.Active, board.Done:
	default:
		return fmt.Errorf("--state %q: want todo, active or done", state)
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
	_, _ = fmt.Fprintln(w, "ID\tTASK\tREPO\tSTATE\tBOX\tPR\tHARNESS")
	unasked := unaskedHarness()
	for _, t := range tasks {
		_, _ = fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, truncateLine(boardTitle(t), boardTaskWidth),
			repoLabel(t.Repo), t.State, orDash(t.Box), orDash(prCell(t)), orDash(taskHarness(t, unasked)))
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
// is made: it is what a second open finds. was is the box the task had
// when the start was decided on: another onctl that gave it one since has
// started it, and this start mustn't make a second box.
func startingTask(id int, was, box string) error {
	return board.Update(boardPath(), func(f *board.File) error {
		t := f.Get(id)
		if t == nil {
			return fmt.Errorf("no task #%d on the Board", id)
		}
		if t.Box != was {
			return fmt.Errorf("task #%d was started meanwhile, on %s", id, t.Box)
		}
		t.State, t.Box = board.Active, box
		return nil
	})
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
				t.State, t.Box = board.Active, it.Runs[n-1].Box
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
