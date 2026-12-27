package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/harness"
	boxrun "github.com/cdalar/onctl/pkg/run"
	tea "github.com/charmbracelet/bubbletea"
)

// `:board`: the tasks in board.json (board.go), one row each, in the
// file's order, and nothing else. enter takes you to a task's agent:
// attached to its box when that's there, else a new box started with the
// task as its first message, attached. n adds one: the repository is
// picked from a list (tuirepos.go), then the task typed -- or left empty,
// for a session on the repository with nothing asked of the agent yet.
//
// The one thing not in the file is whether a task's agent is waiting for
// you: the agents' boxes are polled on every tick once the Board has been
// opened, in whichever view is showing, so a desktop notification still
// goes out when one starts waiting. The poll also writes a pull request
// the agent opened into its task, and its session's title (recordReported). The file itself is read when the Board
// opens, after an action, on R, and on every tick while it shows.

// boardTaskWidth is the most of a task's first line the Board shows.
const boardTaskWidth = 50

var boardView = &tableView{
	name:     "board",
	title:    "Board",
	resource: "board",
	columns:  []string{"ID", "TASK", "REPO", "STATE", "BOX", "PR", "HARNESS"},
	stateCol: 3,
	empty:    "Nothing on the board. Press n to add a task.",
	hotkeys:  []hotkey{{"enter", "open"}, {"n", "new"}, {"h", "harness"}, {"o", "open PR"}, {"ctrl-d", "delete"}},
	rows: func(m *tuiModel) []tableRow {
		rows := make([]tableRow, 0, len(m.tasks))
		for _, t := range m.tasks {
			state, colour := m.taskState(t)
			rows = append(rows, tableRow{key: strconv.Itoa(t.ID), state: colour, cells: []string{
				strconv.Itoa(t.ID), truncateLine(boardTitle(t), boardTaskWidth), orDash(repoLabel(t.Repo)),
				state, orDash(t.Box), orDash(prLabel(t.PR)), orDash(t.Harness),
			}})
		}
		return rows
	},
}

// noTask is the TASK cell of a session started with nothing asked of the
// agent.
const noTask = "(no task)"

// boardTitle is t's TASK cell: its first line.
func boardTitle(t *board.Task) string {
	if title := t.Title(); title != "" {
		return title
	}
	return noTask
}

// taskState is t's STATE cell, from the file, and how it's coloured; on
// a working task, what its box says: waiting for you, or gone.
func (m *tuiModel) taskState(t *board.Task) (state, colour string) {
	switch t.State {
	case board.Done:
		return "done", "done"
	case board.Todo:
		return "todo", ""
	}
	if t.Box == "" || !m.loaded["runs"] {
		return string(t.State), "running"
	}
	switch r := findRun(m.runs, t.Box); {
	case r == nil && m.vm(t.Box) != nil:
		return "can't reach the box", "blocked"
	case r == nil:
		return "box gone: enter starts a new one", "dead"
	case r.Err != "":
		return "can't reach the box", "blocked"
	case r.Status == boxrun.NotStarted:
		return "agent not started: enter starts it", "dead"
	case r.Status == boxrun.Paused:
		return "paused: enter continues", "paused"
	case r.Status == boxrun.Dead, r.Status == boxrun.Stopped:
		return "stopped: enter continues", "paused"
	case r.Waiting():
		return "waiting for you", "blocked"
	}
	return "working", "running"
}

// boardTask is the Board's task with row key key, nil for none.
func (m *tuiModel) boardTask(key string) *board.Task {
	for _, t := range m.tasks {
		if strconv.Itoa(t.ID) == key {
			return t
		}
	}
	return nil
}

// boardCount is the Board tile's line: "5 tasks, 1 waiting".
func (m tuiModel) boardCount() string {
	if !m.loaded["board"] {
		return "open to list"
	}
	open, waiting := 0, 0
	for _, t := range m.tasks {
		if t.State == board.Done {
			continue
		}
		open++
		if s, _ := m.taskState(t); s == "waiting for you" {
			waiting++
		}
	}
	switch {
	case open == 0:
		return "empty"
	case waiting > 0:
		return fmt.Sprintf("%s, %d waiting", plural(open, "task"), waiting)
	}
	return plural(open, "task")
}

// listBoard lists what the Board shows: the file, and the agents' boxes.
func (m *tuiModel) listBoard() tea.Cmd {
	return tea.Batch(m.list("runs"), m.listTasks())
}

// listTasks reads board.json.
func (m *tuiModel) listTasks() tea.Cmd {
	if m.loading["board"] {
		return nil
	}
	m.loading["board"] = true
	return func() tea.Msg {
		msg := tuiListMsg{resource: "board"}
		if f, err := loadBoard(); err != nil {
			msg.err = err
		} else {
			msg.tasks = f.Tasks
		}
		return msg
	}
}

// recordReported writes into each task what its box says of its agent's
// work: the pull request it opened, when the task has none yet, and the
// session's title, whenever it changed. The box may go, the file stays.
func (m *tuiModel) recordReported() tea.Cmd {
	type found struct {
		id             int
		box, pr, title string
	}
	var todo []found
	for _, t := range m.tasks {
		r := findRun(m.runs, t.Box)
		if t.Box == "" || r == nil {
			continue
		}
		f := found{id: t.ID, box: t.Box}
		if t.PR == "" && r.PR != "" {
			f.pr = r.PR
			t.PR = r.PR // the Board's copy too, so the next poll doesn't write it again
		}
		if r.Title != "" && r.Title != t.Session {
			f.title = r.Title
			t.Session = r.Title
		}
		if f.pr != "" || f.title != "" {
			todo = append(todo, f)
		}
	}
	if len(todo) == 0 {
		return nil
	}
	return func() tea.Msg {
		for _, f := range todo {
			if err := board.Change(boardPath(), f.id, func(t *board.Task) {
				if t.Box != f.box {
					return
				}
				if f.pr != "" && t.PR == "" {
					t.PR = f.pr
				}
				if f.title != "" {
					t.Session = f.title
				}
			}); err != nil {
				return tuiFlashMsg{text: fmt.Sprintf("writing what #%d's box says on the Board: %v", f.id, err), isErr: true}
			}
		}
		return nil
	}
}

// handleBoardKey is the Board's own keys; ok is false for the keys every
// table has.
func (m tuiModel) handleBoardKey(key string) (next tea.Model, cmd tea.Cmd, ok bool) {
	if key == "n" {
		next, cmd = m.pickRepo()
		return next, cmd, true
	}
	var t *board.Task
	if r := m.currentRow(); r != nil {
		t = m.boardTask(r.key)
	}
	switch key {
	case "enter", "o", "h", "ctrl+d":
		if t == nil {
			return m, nil, true
		}
	default:
		return m, nil, false
	}
	switch key {
	case "enter":
		next, cmd = m.openTask(*t)
		return next, cmd, true
	case "h":
		if t.Box != "" {
			return m, m.fail("#%d has its box already: its agent got its harness when it started", t.ID), true
		}
		next, cmd = m.askText(taskForRules, strconv.Itoa(t.ID), "The harness for this task's agent: none, pr-only, pr-merge, another's name or a directory (empty: Settings' Harness)")
		nm := next.(tuiModel)
		nm.task.SetValue(t.Harness)
		nm.task.CursorEnd()
		return nm, cmd, true
	case "o":
		if t.PR == "" {
			return m, m.fail("#%d has no pull request yet", t.ID), true
		}
		openbrowser(t.PR)
		return m, nil, true
	case "ctrl+d":
		id := t.ID
		lines := []string{"Takes it off the Board."}
		if t.Box != "" {
			lines = append(lines, t.Box+" stays: ctrl-d on :vms deletes it.")
		}
		m.ask(fmt.Sprintf("Delete #%d?", id), lines, func(m tuiModel) (tea.Model, tea.Cmd) {
			return m, m.boardAct(id, "delete", func(f *board.File) error {
				for i, t := range f.Tasks {
					if t.ID == id {
						f.Tasks = append(f.Tasks[:i], f.Tasks[i+1:]...)
						return nil
					}
				}
				return fmt.Errorf("no task #%d on the Board", id)
			})
		})
		return m, nil, true
	}
	return m, nil, false
}

// boardAct changes the file in the background, flashing that it did
// verb to task id and listing the Board again.
func (m *tuiModel) boardAct(id int, verb string, do func(f *board.File) error) tea.Cmd {
	name := "#" + strconv.Itoa(id)
	m.pending[name] = verb
	return tea.Batch(func() tea.Msg {
		return tuiActionMsg{name: name, verb: verb, relist: "board", err: board.Update(boardPath(), do)}
	}, m.spinIfBusy())
}

// pickRepo is n: the repo pick over the Board, its filter ready, so that
// typing narrows the list and enter picks.
func (m tuiModel) pickRepo() (tea.Model, tea.Cmd) {
	m.push(page{kind: pageTable, view: reposView})
	m.filter.SetValue("")
	m.filtering = true
	return m, tea.Batch(m.filter.Focus(), m.list("repos"), m.spinIfBusy(),
		m.say("which repo is the task on? type to filter, enter picks it, esc cancels"))
}

// askBoardTask asks for a task on repo, the one picked.
func (m tuiModel) askBoardTask(repo string) (tea.Model, tea.Cmd) {
	return m.askText(taskForBoard, repo, "what should the agent do on "+repoLabel(repo)+"? (empty: a session with no task)")
}

// tuiHarnessMsg is the harnesses a new task can be given, listed in the
// background: the pick that follows the task's text.
type tuiHarnessMsg struct {
	repo, text string
	entries    []harness.Entry
}

// listHarnesses lists the harnesses; a variable so tests say what there
// is. A harness repository that can't be reached only leaves its own
// out, as in `onctl harness ls`.
var listHarnesses = func(ctx context.Context) ([]harness.Entry, error) {
	s, err := harnessStore(nil)
	if err != nil {
		return nil, err
	}
	return s.List(ctx)
}

// maxHarnessChoices is how many harnesses the pick has keys for, 1 being
// Settings': h on the task takes any other.
const maxHarnessChoices = 9

// pickHarness follows the task's text: which harness the task's agent
// works under. The list comes in the background; with none to pick from
// the task is added as it is, under Settings'.
func (m tuiModel) pickHarness(repo, text string) (tea.Model, tea.Cmd) {
	m.pending["a task"] = "add"
	return m, tea.Batch(func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		entries, _ := listHarnesses(ctx)
		return tuiHarnessMsg{repo: repo, text: text, entries: entries}
	}, m.spinIfBusy())
}

// harnessDialog is the pick: Settings' harness (what a task without one
// gets), then the harnesses there are. Esc leaves the task unadded.
func (m tuiModel) harnessDialog(msg tuiHarnessMsg) (tea.Model, tea.Cmd) {
	var usable []harness.Entry
	for _, e := range msg.entries {
		if e.Error == "" {
			usable = append(usable, e)
		}
	}
	if len(usable) == 0 {
		return m.addTask(msg.repo, msg.text, "")
	}
	delete(m.pending, "a task")
	usable = usable[:min(len(usable), maxHarnessChoices-1)]
	body := []string{"The harness for this task's agent:", "", "1  Settings' harness (empty: pr-only for a task)"}
	choices := []tuiChoice{{key: "1", label: "Settings'", do: func(m tuiModel) (tea.Model, tea.Cmd) {
		return m.addTask(msg.repo, msg.text, "")
	}}}
	for i, e := range usable {
		name, k := e.Name, strconv.Itoa(i+2)
		line := k + "  " + name
		if e.Description != "" {
			line += " - " + truncateLine(e.Description, 50)
		}
		body = append(body, line)
		choices = append(choices, tuiChoice{key: k, label: name, do: func(m tuiModel) (tea.Model, tea.Cmd) {
			return m.addTask(msg.repo, msg.text, name)
		}})
	}
	body = append(body, "", "none for no harness, or another's name: h on the task")
	m.choose("Harness for the new task", body, choices...)
	return m, nil
}

// addTask adds text on repo to the Board, under the harness rules ("":
// Settings'), and leaves the repo pick for it. An empty text is a session
// with nothing asked of the agent.
func (m tuiModel) addTask(repo, text, rules string) (tea.Model, tea.Cmd) {
	if m.top().view == reposView {
		m.pop()
	}
	m.filter.SetValue("") // the pick's, not the Board's
	m.pending["a task"] = "add"
	return m, tea.Batch(func() tea.Msg {
		msg := tuiActionMsg{name: "a task", verb: "add", relist: "board"}
		t, err := addBoardTask(repo, text, rules)
		if err != nil {
			msg.err = err
		} else {
			msg.result = fmt.Sprintf("added #%d on %s: enter starts it", t.ID, repoLabel(t.Repo))
		}
		return msg
	}, m.spinIfBusy())
}

// taskOpening is what opening a task does.
type taskOpening int

const (
	openNewBox   taskOpening = iota // a new box, with the task as the first message
	openAttach                      // to the agent running on its box
	openStart                       // the agent on its box, where it never started: with the task
	openContinue                    // the conversation on its box: resumed, the agent started again if need be
)

// howToOpen is what opening a task on box does: r is the run there, nil
// for none, and exists whether the provider has the box at all -- one that
// can't be asked is there too, and mustn't be left for a new one.
func howToOpen(box string, r *boxrun.Run, exists bool) taskOpening {
	switch {
	case box == "" || (r == nil && !exists):
		return openNewBox
	case r == nil || r.Down() || r.Status == boxrun.Stopped:
		return openContinue
	case r.Status == boxrun.NotStarted:
		return openStart
	}
	return openAttach
}

// openTask is enter on a task, once the boxes are listed (howToOpen). A
// new box is written into the file before it is made. A start that ends
// with no box puts the task back to todo (tuiClaudeDoneMsg).
func (m tuiModel) openTask(t board.Task) (tea.Model, tea.Cmd) {
	r := findRun(m.runs, t.Box)
	if r == nil && !m.loaded["runs"] {
		return m, tea.Batch(m.list("runs"), m.say("listing the agents' boxes first: enter again in a moment"))
	}
	switch howToOpen(t.Box, r, m.vm(t.Box) != nil) {
	case openAttach:
		return m.attachRun(*r)
	case openStart:
		return m.claudeChildFor(t.ID, fmt.Sprintf("#%d", t.ID), t.Box, sessionArgs(t.Repo, t.Box, t.Task, t.Harness))
	case openContinue:
		return m.claudeChildFor(t.ID, fmt.Sprintf("#%d", t.ID), t.Box, continueArgs(t.Repo, t.Box))
	}
	taken := map[string]bool{}
	for _, vm := range m.vms {
		taken[vm.Name] = true
	}
	for _, r := range m.runs {
		taken[r.Box] = true
	}
	box, err := newTaskBox(t.Repo, t.Task, func(s string) bool { return taken[s] })
	if err != nil {
		return m, m.fail("#%d: %v", t.ID, err)
	}
	if err := startingTask(t.ID, box); err != nil {
		return m, m.fail("#%d: %v", t.ID, err)
	}
	if mt := m.boardTask(strconv.Itoa(t.ID)); mt != nil {
		mt.State, mt.Box = board.Working, box // until the file is read again
	}
	return m.claudeChildFor(t.ID, fmt.Sprintf("#%d", t.ID), box, sessionArgs(t.Repo, box, t.Task, t.Harness))
}

// taskStartDone is the end of `onctl agent` on task item's new box: the
// task back to todo when the box never got made, said either way.
func taskStartDone(item int, box, failure string) tea.Cmd {
	return func() tea.Msg {
		msg := tuiActionMsg{name: "#" + strconv.Itoa(item), verb: "start", relist: "board",
			result: fmt.Sprintf("#%d's agent is working: enter goes to it", item)}
		reverted, err := taskStartEnded(item, box)
		switch {
		case err != nil:
			msg.err = err
		case reverted && failure != "":
			msg.err = fmt.Errorf("%s; it's todo again", failure)
		case reverted:
			msg.err = fmt.Errorf("its box %s wasn't made; it's todo again", box)
		case failure != "":
			msg.err = fmt.Errorf("%s (%s is kept: enter tries again)", failure, box)
		}
		return msg
	}
}

// sessionArgs is the `onctl agent` command line of a session on repo, on
// the new box box, with first as its first message: in the multiplexer
// Settings name, else herdr (for its status, and so you can attach to the
// agent's own screen), asked for a pull request at the end. With no first
// message the agent is asked nothing: it waits for you. It isn't attached
// to: the Board starts a session, and enter on it attaches. extra goes
// before the agent settings.
//
// A task's agent works with nobody watching, permissions off, so it gets
// the pr-only harness (pull request, never merge) unless you chose its
// harness yourself: the task's own (rules), Settings' Harness, "none"
// included, or a default harness. The task's wins over Settings'.
func sessionArgs(repo, box, first, rules string, extra ...string) []string {
	args := tuiChildArgs(append([]string{"agent", "--repo", repo}, extra...)...)
	args = append(args, "--box", box, "--detach")
	if v, _ := findAgentSetting("mux").value(agentFileSettings()); v == "" {
		args = append(args, "--mux", "herdr") // the agent settings give it otherwise
	}
	if strings.TrimSpace(first) != "" {
		args = append(args, "--prompt", first+boxrun.PRInstructionFor(repo))
	}
	settings := tuiAgentArgs()
	set := slices.Index(settings, "--harness")
	switch {
	case rules != "":
		if set >= 0 {
			settings = slices.Delete(settings, set, set+2)
		}
		args = append(args, "--harness", rules)
	case strings.TrimSpace(first) != "" && set < 0 && !hasDefaultHarness():
		args = append(args, "--harness", harness.PROnly)
	}
	return append(args, settings...)
}

// hasDefaultHarness says whether ~/.onctl/harness/default is there: the
// harness every run gets without being asked.
func hasDefaultHarness() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	st, err := os.Stat(filepath.Join(home, boxrun.CLI.Dir, "harness", "default"))
	return err == nil && st.IsDir()
}

// continueArgs is the `onctl agent` command line that carries on with the
// session on box, in the multiplexer the box has it in.
func continueArgs(repo, box string) []string {
	return append(tuiChildArgs("agent", "--repo", repo, "--box", box, "--continue"), tuiAgentArgs()...)
}

// prNumber finds the number in a pull request's URL: GitHub's .../pull/N,
// Azure DevOps' .../pullrequest/N.
func prOf(url string) int {
	i := strings.LastIndex(url, "/pull")
	if i < 0 {
		return 0
	}
	rest := url[i+len("/pull"):]
	rest = strings.TrimPrefix(rest, "request")
	rest = strings.TrimPrefix(rest, "/")
	if j := strings.IndexAny(rest, "/?#"); j >= 0 {
		rest = rest[:j]
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}
