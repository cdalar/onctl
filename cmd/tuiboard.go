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

	"github.com/cdalar/onctl/internal/providerfc"
	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/harness"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/cdalar/onctl/pkg/run/vm"
	tea "github.com/charmbracelet/bubbletea"
)

// `:board`: the tasks in board.json (board.go), one row each, in the
// file's order, and nothing else. enter takes you to a task's agent:
// attached to its box when that's there, else a new box started with the
// task as its first message, attached. n adds one: the repository is
// picked from a list (tuirepos.go), then the task typed -- or left empty,
// for a session on the repository with nothing asked of the agent yet. e
// changes the text of a task that is still todo: once it has started, its
// agent has the text already.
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
	name:       "board",
	title:      "Board",
	resource:   "board",
	columns:    []string{"ID", "TASK", "REPO", "STATE", "AGENT", "BOX", "PR", "HARNESS"},
	stateCol:   4,
	lastVaries: true,
	empty:      "Nothing on the board. Press n to add a task.",
	hotkeys:    []hotkey{{"enter", "open"}, {"d", "describe"}, {"s", "start"}, {"ctrl-r", "restart"}, {"n", "new"}, {"e", "edit"}, {"h", "harness"}, {"o", "open PR"}, {"l", "log"}, {"space", "select"}, {"ctrl-a", "select all"}, {"ctrl-d", "delete"}, {"v", "cards"}, {"0-4", "state"}},
	rows: func(m *tuiModel) []tableRow {
		rows := make([]tableRow, 0, len(m.tasks))
		unasked := unaskedHarness()
		for _, t := range m.tasks {
			agent, colour := m.taskAgent(t)
			if !boardShows(m.boardOnly, t, agent) {
				continue
			}
			colours := map[int]string{3: string(t.State)}
			if t.PR != "" {
				colours[6] = prColour(t.PRState)
			}
			rows = append(rows, tableRow{key: strconv.Itoa(t.ID), state: colour, colours: colours, dim: t.State == board.Done, cells: []string{
				strconv.Itoa(t.ID), truncateLine(boardTitle(t), boardTaskWidth), orDash(repoLabel(t.Repo)),
				stateCell(t.State), orDash(m.agentWithProgress(t, agentCell(agent, colour))), orDash(t.Box), orDash(prCell(t)), orDash(taskHarness(t, unasked)),
			}})
		}
		return rows
	},
}

// The Board is read by its marks and colours before its words: a mark
// for where the task is, and one for what its agent is at. One mark, ▲,
// is every agent that waits for you, whichever way.
var stateIcons = map[board.State]string{board.Todo: "○", board.Active: "◐", board.Done: "✔"}

const waitingIcon = "▲"

// stateCell is a task's STATE cell: its mark, then the word.
func stateCell(s board.State) string {
	if icon := stateIcons[s]; icon != "" {
		return icon + " " + string(s)
	}
	return string(s)
}

// prIcons mark what became of a task's pull request: still open, merged,
// or closed without being merged.
var prIcons = map[board.PRState]string{board.PROpen: "○", board.PRMerged: "✔", board.PRClosed: "✘"}

// prCell is a task's PR cell: its state's mark, then #N; "" for none.
func prCell(t *board.Task) string {
	if icon := prIcons[t.PRState]; icon != "" && t.PR != "" {
		return icon + " " + prLabel(t.PR)
	}
	return prLabel(t.PR)
}

// prColour is how prCell is coloured: GitHub's colours for the state,
// blue while it isn't known.
func prColour(s board.PRState) string {
	if s == "" {
		return "pr"
	}
	return "pr-" + string(s)
}

// agentCell is the AGENT cell for taskAgent's words and colour: a mark
// before them -- ● at work, ▲ waiting for you, ‖ paused or stopped, ✘
// gone or never started, ! out of reach -- and "" for no agent.
func agentCell(agent, colour string) string {
	icon := "!"
	switch {
	case agent == "":
		return ""
	case colour == string(board.Done):
		return agent // a done task's box, not its agent: no mark
	case colour == "pending":
		icon = "◌"
	case agent == agentAsks || agent == agentYourTurn:
		icon = waitingIcon
	case colour == "running":
		icon = "●"
	case colour == "paused":
		icon = "‖"
	case colour == "dead":
		icon = "✘"
	}
	return icon + " " + agent
}

// agentWithProgress is cell, a task's AGENT cell, with how far a start of
// it has got after it: the box made, the repository cloned, the agent
// set up.
func (m *tuiModel) agentWithProgress(t *board.Task, cell string) string {
	if _, progress, _ := m.taskPending(t); progress != "" {
		return cell + " · " + truncateLine(progress, boardProgressWidth)
	}
	return cell
}

// boardTally is the Board's title after its count: how many tasks are in
// each state and how many agents wait for you, by their marks and in
// their colours, whatever the filters show. The states with none are
// left out.
func (m *tuiModel) boardTally() string {
	counts := map[board.State]int{}
	waiting := 0
	for _, t := range m.tasks {
		counts[t.State]++
		if agent, _ := m.taskAgent(t); agent == agentAsks || agent == agentYourTurn {
			waiting++
		}
	}
	var out string
	for _, s := range []board.State{board.Todo, board.Active, board.Done} {
		if counts[s] > 0 {
			out += " " + k9s.state[string(s)].Render(fmt.Sprintf("%s %d", stateIcons[s], counts[s]))
		}
	}
	if waiting > 0 {
		out += " " + k9s.state["blocked"].Render(fmt.Sprintf("%s %d", waitingIcon, waiting))
	}
	return out
}

// boardFilters are the Board's number keys: each lists only the tasks in
// one state, 0 lists them all again. The first three are the file's
// states, in the order a task goes through them. The fourth isn't a state
// of the file: it is the tasks whose agent waits for you, which is what
// you most often open the Board to find.
var boardFilters = map[string]string{
	"0": "",
	"1": string(board.Todo),
	"2": string(board.Active),
	"3": string(board.Done),
	"4": boardWaiting,
}

// boardWaiting is the filter for the tasks whose agent waits for you.
const boardWaiting = "waiting"

// boardShows says whether the Board filtered to only lists t, whose
// AGENT cell is agent.
func boardShows(only string, t *board.Task, agent string) bool {
	switch only {
	case "":
		return true
	case boardWaiting:
		return agent == agentAsks || agent == agentYourTurn
	}
	return string(t.State) == only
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

// The AGENT cell's words for an agent that waits for you, which are not
// the task's: it asks you something in the middle of its work, or its
// turn ended and the next move is yours. Neither says the task is done.
const (
	agentAsks     = "asking you"
	agentYourTurn = "your turn"
)

// agentSaved is the AGENT cell of a task with no box and its conversation
// kept on this machine.
const agentSaved = "saved"

// pendingWords is the AGENT cell of a task on its way to a box, by what
// is being done to it (m.pending): its old box looked at and deleted (h
// on a started task, tuiboardharness.go), then its agent started.
var pendingWords = map[string]string{"check": "checking its box", "move": "deleting its box", "delete": "deleting its box", "start": "starting"}

// taskPending is what is being done to t behind the screen, in a word or
// two, and the last line of its progress ("" for none yet); busy is false
// for a task nothing is being done to.
func (m *tuiModel) taskPending(t *board.Task) (doing, progress string, busy bool) {
	key := fmt.Sprintf("#%d", t.ID)
	verb, busy := m.pending[key]
	if !busy {
		return "", "", false
	}
	if doing = pendingWords[verb]; doing == "" {
		doing = "busy"
	}
	if verb == "start" {
		progress = m.progress[key]
		// A start that waits for memory or disk isn't starting, and may
		// wait for hours: the cell says so, and the progress says why.
		if why, waits := strings.CutPrefix(progress, vm.RoomWait); waits {
			doing, progress = "waiting for room", why
		}
	}
	return doing, progress, true
}

// boardProgressWidth is the most of a start's progress a row shows.
const boardProgressWidth = 40

// taskAgent is t's AGENT cell and how it's coloured: what the box of a
// active task says of its agent, or of itself, in a word or two --
// what enter then does is the header's and the help's to say. STATE is the
// file's, and says nothing of the agent.
func (m *tuiModel) taskAgent(t *board.Task) (agent, colour string) {
	if doing, _, busy := m.taskPending(t); busy {
		return doing, "pending"
	}
	if t.State == board.Done {
		// Not the agent but its box: how long it has left (tuiboarddone.go).
		if t.Box != "" && m.loaded["vms"] && m.vm(t.Box) != nil {
			return doneBoxWord(t.Done, time.Now()), string(board.Done)
		}
		return "", ""
	}
	if t.State != board.Active || t.Box == "" || !m.loaded["runs"] {
		return "", ""
	}
	switch r := findRun(m.runs, t.Box); {
	case r == nil && m.vm(t.Box) != nil:
		return "unreachable", "blocked"
	case r == nil && m.saved[t.Box] != "":
		// The box is gone, the conversation isn't: enter carries on with
		// it on a new box. Where it runs is onctl's business.
		return agentSaved, "paused"
	case r == nil:
		return "box gone", "dead"
	case r.Err != "":
		return "unreachable", "blocked"
	case r.Status == boxrun.NotStarted:
		return "not started", "dead"
	case r.Status == boxrun.Paused:
		return "paused", "paused"
	case r.Status == boxrun.Dead, r.Status == boxrun.Stopped:
		return "stopped", "paused"
	case r.Status == "blocked":
		return agentAsks, "blocked"
	case r.Waiting():
		return agentYourTurn, "blocked"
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

// markedTaskList is the tasks space selected (markedTasks), in the file's
// order, whether or not the filters show them.
func (m *tuiModel) markedTaskList() []*board.Task {
	var out []*board.Task
	for _, t := range m.tasks {
		if m.markedTasks[t.ID] {
			out = append(out, t)
		}
	}
	return out
}

// pruneMarkedTasks drops from the selection the tasks that are off the
// Board, once the file is read again: a later one of the same id mustn't
// be selected.
func (m *tuiModel) pruneMarkedTasks() {
	on := map[int]bool{}
	for _, t := range m.tasks {
		on[t.ID] = true
	}
	for id := range m.markedTasks {
		if !on[id] {
			delete(m.markedTasks, id)
		}
	}
}

// selectListedTasks is ctrl-a: every task the Board lists, after the
// state and / filters, is selected -- so 2, ctrl-a, ctrl-d deletes the
// active ones. When they all are already, ctrl-a again unselects them.
func (m *tuiModel) selectListedTasks() {
	var ids []int
	all := true
	for _, r := range m.rows() {
		if t := m.boardTask(r.key); t != nil {
			ids = append(ids, t.ID)
			all = all && m.markedTasks[t.ID]
		}
	}
	for _, id := range ids {
		if all {
			delete(m.markedTasks, id)
		} else {
			m.markedTasks[id] = true
		}
	}
}

// selectedCount is how many rows of the top table are selected: VMs on
// :vms, tasks on the Board, none anywhere else.
func (m *tuiModel) selectedCount() int {
	switch m.top().view {
	case vmsView:
		return len(m.markedVMs())
	case boardView:
		return len(m.markedTaskList())
	}
	return 0
}

// rowMarked says whether the top table's row with key key is selected.
func (m *tuiModel) rowMarked(key string) bool {
	switch m.top().view {
	case vmsView:
		return m.marked[key]
	case boardView:
		id, err := strconv.Atoi(key)
		return err == nil && m.markedTasks[id]
	}
	return false
}

// hostProblems is what this host lacks to make a box on the current
// provider, for the Board to say before a task is written rather than its
// start after: fc's, which needs root, KVM, firecracker, a kernel and a
// root filesystem, none of which onctl gets by itself. A variable for
// tests.
var hostProblems = func() []string {
	if cloudProvider != "fc" || hostOS != "linux" {
		return nil
	}
	return providerfc.HostProblems(providerfc.GetConfig())
}

// hostNotice is the Board's lines under the tasks for hostProblems, none
// when the host is ready.
func (m tuiModel) hostNotice(w int) []string {
	if len(m.hostProblems) == 0 {
		return nil
	}
	lines := []string{"", " " + k9s.flashErr.Render(fmt.Sprintf("This host can't make %s boxes yet:", cloudProvider))}
	for _, p := range m.hostProblems {
		for i, l := range wrapLines(p, max(w-6, 20)) {
			bullet := "   "
			if i == 0 {
				bullet = " - "
			}
			lines = append(lines, bullet+l)
		}
	}
	return lines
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
			msg.tasks, msg.saved = f.Tasks, savedConversations(f.Tasks)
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
	switch key {
	case "n":
		next, cmd = m.pickRepo()
		return next, cmd, true
	case "v":
		m.boardCards = !m.boardCards
		return m, nil, true
	case "esc":
		// After the / filter, which esc clears first: the selection, then
		// the state filter.
		if m.filter.Value() == "" && len(m.markedTasks) > 0 {
			clear(m.markedTasks)
			return m, nil, true
		}
		if m.filter.Value() == "" && m.boardOnly != "" {
			m.boardOnly = ""
			return m, nil, true
		}
	case " ":
		// Select the row's task, or not any more, and go on to the next.
		if r := m.currentRow(); r != nil {
			if t := m.boardTask(r.key); t != nil {
				if m.markedTasks[t.ID] {
					delete(m.markedTasks, t.ID)
				} else {
					m.markedTasks[t.ID] = true
				}
			}
			m.move(1)
		}
		return m, nil, true
	case "ctrl+a":
		m.selectListedTasks()
		return m, nil, true
	case "ctrl+d":
		// With tasks selected, ctrl-d is about those, wherever the cursor
		// is and whether or not the filter shows them.
		if marked := m.markedTaskList(); len(marked) > 0 {
			next, cmd = m.askDeleteTasks(marked)
			return next, cmd, true
		}
	}
	if only, ok := boardFilters[key]; ok {
		if only == m.boardOnly {
			only = "" // the same key again: all of them
		}
		m.boardOnly = only
		return m, nil, true
	}
	if m.boardCards {
		// The cards are a grid: the arrows move across it, and up and
		// down by a row of cards. (h is the harness, so no h/l.)
		switch key {
		case "left":
			m.move(-1)
			return m, nil, true
		case "right":
			m.move(1)
			return m, nil, true
		case "up", "k":
			m.move(-m.boardCols())
			return m, nil, true
		case "down", "j":
			m.move(m.boardCols())
			return m, nil, true
		}
	}
	var t *board.Task
	if r := m.currentRow(); r != nil {
		t = m.boardTask(r.key)
	}
	switch key {
	case "enter", "d", "s", "ctrl+r", "o", "e", "h", "l", "ctrl+d":
		if t == nil {
			return m, nil, true
		}
	default:
		return m, nil, false
	}
	// A task that is on its way to a box is left alone until it is there:
	// enter then would start a second agent on a box that is half made,
	// and hand it the terminal until the box answers.
	if doing, _, busy := m.taskPending(t); busy && key != "o" && key != "l" && key != "d" {
		return m, m.say("#%d is %s: wait for that to end", t.ID, doing), true
	}
	switch key {
	case "enter":
		next, cmd = m.openTask(*t)
		return next, cmd, true
	case "d":
		next, cmd = m.openTaskDetails(*t)
		return next, cmd, true
	case "s":
		next, cmd = m.startTaskNow(*t)
		return next, cmd, true
	case "ctrl+r":
		if t.Box == "" {
			return m, m.fail("#%d has no box to start again from: s starts it", t.ID), true
		}
		next, cmd = m.openRestart(*t)
		return next, cmd, true
	case "e":
		next, cmd = m.editTask(*t)
		return next, cmd, true
	case "h":
		next, cmd = m.openHarnessPick(t.ID)
		return next, cmd, true
	case "l":
		next, cmd = m.openTaskLog(*t)
		return next, cmd, true
	case "o":
		if t.PR == "" {
			return m, m.fail("#%d has no pull request yet", t.ID), true
		}
		openbrowser(t.PR)
		return m, nil, true
	case "ctrl+d":
		next, cmd = m.askDeleteTask(t)
		return next, cmd, true
	}
	return m, nil, false
}

// askDeleteTask is ctrl-d on one task: the question, then deleteTask.
func (m tuiModel) askDeleteTask(t *board.Task) (tea.Model, tea.Cmd) {
	if t.Box != "" && !m.loaded["vms"] {
		return m, tea.Batch(m.list("vms"), m.say("listing the boxes first: ctrl-d again in a moment"))
	}
	id, box := t.ID, t.Box
	if m.vm(box) == nil {
		box = "" // gone already: only the task goes
	}
	lines := []string{"Takes it off the Board."}
	if box != "" {
		lines = []string{"Takes it off the Board and deletes " + box + ", with whatever on it isn't pushed."}
		if agent, _ := m.taskAgent(t); agent == "working" {
			lines = append(lines, "Its agent is at work: what it is in the middle of is cut off.")
		}
	}
	m.ask(fmt.Sprintf("Delete #%d?", id), lines, func(m tuiModel) (tea.Model, tea.Cmd) {
		return m, m.deleteTask(id, box)
	})
	return m, nil
}

// askDeleteTasks is ctrl-d with tasks selected: one question about all of
// them that nothing is being done to, naming them and the boxes that go
// with them, then each is deleted as askDeleteTask would. One selected
// task is asked about as the cursor's would be.
func (m tuiModel) askDeleteTasks(marked []*board.Task) (tea.Model, tea.Cmd) {
	var idle []*board.Task
	for _, t := range marked {
		if _, _, busy := m.taskPending(t); !busy {
			idle = append(idle, t)
		}
	}
	switch len(idle) {
	case 0:
		return m, m.say("the selected tasks are busy: wait for that to end")
	case 1:
		return m.askDeleteTask(idle[0])
	}
	boxes := false
	for _, t := range idle {
		boxes = boxes || t.Box != ""
	}
	if boxes && !m.loaded["vms"] {
		return m, tea.Batch(m.list("vms"), m.say("listing the boxes first: ctrl-d again in a moment"))
	}
	var names, going []string
	working := 0
	for _, t := range idle {
		names = append(names, fmt.Sprintf("#%d", t.ID))
		if t.Box != "" && m.vm(t.Box) != nil {
			going = append(going, t.Box)
			if agent, _ := m.taskAgent(t); agent == "working" {
				working++
			}
		}
	}
	listed := strings.Join(names[:min(len(names), destroyListed)], ", ")
	if more := len(names) - destroyListed; more > 0 {
		listed += fmt.Sprintf(" and %d more", more)
	}
	body := append(wrapLines(listed, m.alertWidth()), "", "Takes them off the Board.")
	if len(going) > 0 {
		body[len(body)-1] = fmt.Sprintf("Takes them off the Board and deletes %s, with whatever there isn't pushed:", plural(len(going), "box"))
		body = append(body, wrapLines(strings.Join(going, ", "), m.alertWidth())...)
	}
	if working > 0 {
		body = append(body, fmt.Sprintf("%s at work: what is in the middle of being done is cut off.", plural(working, "agent")))
	}
	m.ask(fmt.Sprintf("Delete %d tasks?", len(idle)), body, func(m tuiModel) (tea.Model, tea.Cmd) {
		var cmds []tea.Cmd
		for _, t := range idle {
			now := m.boardTask(strconv.Itoa(t.ID))
			if now == nil || m.pending[fmt.Sprintf("#%d", t.ID)] != "" {
				continue // gone, or being worked on, since the question
			}
			box := now.Box
			if m.vm(box) == nil {
				box = "" // gone already: only the task goes
			}
			cmds = append(cmds, m.deleteTask(now.ID, box))
		}
		return m, tea.Batch(append(cmds, m.say("deleting %d tasks…", len(cmds)))...)
	})
	return m, nil
}

// deleteTask takes task id off the Board, its box deleted first ("" for
// a task whose box is gone already, or that never had one): a task off
// the Board must not leave its box behind. A box that couldn't be
// deleted keeps its task, to try again.
func (m *tuiModel) deleteTask(id int, box string) tea.Cmd {
	name := "#" + strconv.Itoa(id)
	m.pending[name] = "delete"
	c := m.c
	return tea.Batch(func() tea.Msg {
		if box != "" {
			if err := c.Destroy(box); err != nil {
				return tuiActionMsg{name: name, verb: "delete", relist: "board",
					err: fmt.Errorf("%s: %v; the task stays", box, err)}
			}
		}
		err := board.Update(boardPath(), func(f *board.File) error {
			for i, t := range f.Tasks {
				if t.ID == id {
					f.Tasks = append(f.Tasks[:i], f.Tasks[i+1:]...)
					return nil
				}
			}
			return fmt.Errorf("no task #%d on the Board", id)
		})
		var result string
		if box != "" && err == nil {
			result = fmt.Sprintf("deleted %s and %s", name, box)
		}
		return tuiActionMsg{name: name, verb: "delete", relist: "board", err: err, result: result}
	}, m.spinIfBusy())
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

// pickRepo is n: the repo pick over the Board, a plain list -- the arrows
// move, enter picks, / filters when it is long -- not with its filter
// open, so that the keys on the Board still are keys here.
func (m tuiModel) pickRepo() (tea.Model, tea.Cmd) {
	m.push(page{kind: pageTable, view: reposView})
	m.filter.SetValue("")
	return m, tea.Batch(m.list("repos"), m.spinIfBusy(),
		m.say("which repo is the task on? enter picks it, / filters, esc cancels"))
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

// pickTaskHarness follows the task's text: which harness the task's agent
// works under. The list comes in the background; with none to pick from
// the task is added as it is, under Settings'.
func (m tuiModel) pickTaskHarness(repo, text string) (tea.Model, tea.Cmd) {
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
			msg.added = t
			msg.result = fmt.Sprintf("added #%d on %s: enter starts it", t.ID, repoLabel(t.Repo))
		}
		return msg
	}, m.spinIfBusy())
}

// editTask is e: the task prompt with t's text in it, to change. Only
// while t is todo: a started task's agent was given the text already,
// and a done one is the record of what was done (ctrl-r starts either
// again, from the beginning). The prompt is one line, so a task of
// several lines (onctl board add -) isn't flattened into it.
func (m tuiModel) editTask(t board.Task) (tea.Model, tea.Cmd) {
	if t.State != board.Todo {
		return m, m.fail("#%d is %s: only a todo task's text can be changed", t.ID, t.State)
	}
	if strings.Contains(strings.TrimSpace(t.Task), "\n") {
		return m, m.fail("#%d's task is more than one line: it can't be edited here", t.ID)
	}
	next, cmd := m.askText(taskForEdit, strconv.Itoa(t.ID), "what should the agent do on "+repoLabel(t.Repo)+"? (empty: a session with no task)")
	nm := next.(tuiModel)
	nm.task.SetValue(t.Task)
	nm.task.CursorEnd()
	return nm, cmd
}

// setTaskText writes text as task id's, unless the task was started
// meanwhile -- by another onctl, or onctl board start -- in which case
// its agent has the old text, and the task keeps it.
func (m tuiModel) setTaskText(id int, text string) (tea.Model, tea.Cmd) {
	return m, m.boardAct(id, "edit", func(f *board.File) error {
		t := f.Get(id)
		if t == nil {
			return fmt.Errorf("no task #%d on the Board", id)
		}
		if t.State != board.Todo {
			return fmt.Errorf("it is %s now: its agent has the task as it was", t.State)
		}
		t.Task = text
		return nil
	})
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

// openTask is enter on a task, once the boxes are listed (howToOpen): to
// its agent where one is running, else it is started, behind the screen:
// enter again goes to it once it is there. A task with no box asks first
// which image the new one is made from, where the provider lists its
// images (s starts it without asking).
func (m tuiModel) openTask(t board.Task) (tea.Model, tea.Cmd) {
	r := findRun(m.runs, t.Box)
	if r == nil && !m.loaded["runs"] {
		return m, tea.Batch(m.list("runs"), m.say("listing the agents' boxes first: enter again in a moment"))
	}
	switch howToOpen(t.Box, r, m.vm(t.Box) != nil) {
	case openAttach:
		return m.attachRun(*r)
	case openStart:
		return m.claudeChildFor(t.ID, fmt.Sprintf("#%d", t.ID), t.Box, append(sessionArgs(t.Repo, t.Box, t.Task, t.Harness), taskArgs(t)...))
	case openContinue:
		// Behind the screen, as a new box is made: a box that doesn't
		// answer would keep the terminal until ssh gives up on it.
		return m.claudeChildFor(t.ID, fmt.Sprintf("#%d", t.ID), t.Box, append(append(continueArgs(t.Repo, t.Box, t.Harness), "--detach"), taskArgs(t)...))
	}
	if !box.ListsImages(cloudProvider) {
		return m.startNewTask(t, "")
	}
	m.imageFor = t.ID
	m.push(page{kind: pageTable, view: imagePickView})
	m.filter.SetValue("")
	return m, tea.Batch(m.list("images"), m.spinIfBusy(),
		m.say("which image is #%d's box made from? enter on default takes Settings'; esc cancels", t.ID))
}

// startTaskNow is s on a task: its agent started, with nothing asked and
// without going to it. A new box is made from the default image; a paused
// or stopped session is continued. One that is running is left alone. A
// done task with a box is active again (reopenTask), which keeps the box.
func (m tuiModel) startTaskNow(t board.Task) (tea.Model, tea.Cmd) {
	r := findRun(m.runs, t.Box)
	if r == nil && !m.loaded["runs"] {
		return m, tea.Batch(m.list("runs"), m.say("listing the agents' boxes first: s again in a moment"))
	}
	how := howToOpen(t.Box, r, m.vm(t.Box) != nil)
	reopened := t.State == board.Done && how != openNewBox
	if reopened {
		if _, going := m.pending[t.Box]; going {
			return m, m.say("%s is being deleted: s again once it's gone", t.Box)
		}
		if err := reopenTask(&t); err != nil {
			return m, m.fail("#%d: %v", t.ID, err)
		}
		if mt := m.boardTask(strconv.Itoa(t.ID)); mt != nil {
			mt.Reopen(t.Reopened) // until the file is read again
		}
	}
	switch how {
	case openAttach:
		if reopened {
			return m, m.say("#%d is active again, %s stays: enter goes to it", t.ID, t.Box)
		}
		return m, m.say("#%d's agent is running already: enter goes to it", t.ID)
	case openStart:
		return m.claudeChildFor(t.ID, fmt.Sprintf("#%d", t.ID), t.Box, append(sessionArgs(t.Repo, t.Box, t.Task, t.Harness), taskArgs(t)...))
	case openContinue:
		return m.claudeChildFor(t.ID, fmt.Sprintf("#%d", t.ID), t.Box, append(append(continueArgs(t.Repo, t.Box, t.Harness), "--detach"), taskArgs(t)...))
	}
	return m.startNewTask(t, "")
}

// startNewTask starts t on a new box made from image, "" for the default
// (Settings' Default image, else the provider's). The box is written into
// the file before it is made. A start that ends with no box puts the task
// back to todo (tuiClaudeDoneMsg).
func (m tuiModel) startNewTask(t board.Task, image string, extra ...string) (tea.Model, tea.Cmd) {
	return m.startNewTaskTold(t, image, "", extra...)
}

// startNewTaskTold is startNewTask for a task whose agent is told
// something as it carries on with its kept conversation, in place of
// waiting to be spoken to: told, "" for nothing.
func (m tuiModel) startNewTaskTold(t board.Task, image, told string, extra ...string) (tea.Model, tea.Cmd) {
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
	m.autoTried[t.ID] = true
	if err := startingTask(t.ID, t.Box, box); err != nil {
		return m, m.fail("#%d: %v", t.ID, err)
	}
	if mt := m.boardTask(strconv.Itoa(t.ID)); mt != nil {
		mt.State, mt.Box = board.Active, box // until the file is read again
	}
	args := sessionArgs(t.Repo, box, t.Task, t.Harness, append(imageArgs(image), extra...)...)
	// The box it was on is gone and its conversation is kept: the new box
	// carries on with it, in place of the task said again from the start,
	// and with the work kept beside it.
	if m.saved[t.Box] != "" {
		if err := moveConversation(t.Box, box); err != nil {
			return m, m.fail("#%d: its saved conversation: %v", t.ID, err)
		}
		m.saved[box] = m.saved[t.Box]
		args = withConversation(args, conversationDir(box), told)
		args = withWork(args, box)
	}
	return m.claudeChildFor(t.ID, fmt.Sprintf("#%d", t.ID), box, append(args, taskArgs(t)...))
}

// withConversation is sessionArgs' command line carrying on with the
// conversation saved in dir, which takes the place of a first message:
// the agent is told told instead, or with "" waits to be spoken to.
func withConversation(args []string, dir, told string) []string {
	if i := slices.Index(args, "--prompt"); i >= 0 && i+1 < len(args) {
		args = slices.Delete(args, i, i+2)
	}
	if told != "" {
		args = append(args, "--prompt", told)
	}
	return append(args, "--conversation", dir)
}

// imageArgs is `onctl agent`'s flags for a box made from image; none for
// "", the default.
func imageArgs(image string) []string {
	if image == "" {
		return nil
	}
	return []string{"--image", image}
}

// startTaskWith is the image picked for the Board task the pick was
// opened for: the task started on a new box made from it.
func (m tuiModel) startTaskWith(image string) (tea.Model, tea.Cmd) {
	if m.top().view == imagePickView {
		m.pop()
		m.filter.SetValue("")
	}
	t := m.boardTask(strconv.Itoa(m.imageFor))
	if t == nil {
		return m, m.fail("#%d isn't on the Board any more", m.imageFor)
	}
	// A box it got while the pick was open is gone to; one that was
	// deleted is only a name in the file, and the pick is for its new one.
	if howToOpen(t.Box, findRun(m.runs, t.Box), m.vm(t.Box) != nil) != openNewBox {
		return m, m.fail("#%d has a box by now, %s: enter goes to it", t.ID, t.Box)
	}
	return m.startNewTask(*t, image)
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
	settings := agentArgsUnder(rules)
	if strings.TrimSpace(first) != "" && !slices.Contains(settings, "--harness") && !hasDefaultHarness() {
		args = append(args, "--harness", harness.PROnly)
	}
	return append(args, settings...)
}

// agentArgsUnder is tuiAgentArgs with a task's own harness, rules, in
// place of Settings'; "" leaves Settings'.
func agentArgsUnder(rules string) []string {
	args := tuiAgentArgs()
	if rules == "" {
		return args
	}
	if set := slices.Index(args, "--harness"); set >= 0 {
		args = slices.Delete(args, set, set+2)
	}
	return append(args, "--harness", rules)
}

// unaskedHarness is the harness a task without one of its own gets, as
// sessionArgs has it: Settings' Harness, else your default harness
// ("default", which the run picks up itself), else "" for none yet.
func unaskedHarness() string {
	if v, _ := findAgentSetting("harness").value(agentFileSettings()); v != "" {
		return v
	}
	if hasDefaultHarness() {
		return "default"
	}
	return ""
}

// taskHarness is the harness t's agent works under, for the Board's
// HARNESS column: the task's own, else unasked (unaskedHarness), else
// pr-only for a task with something asked of its agent; "" for a session
// with no task and no rules. Worked out from today's Settings, as
// sessionArgs would: a task started before Settings changed got what
// they said then.
func taskHarness(t *board.Task, unasked string) string {
	switch {
	case t.Harness != "":
		return t.Harness
	case unasked != "":
		return unasked
	case strings.TrimSpace(t.Task) != "":
		return harness.PROnly
	}
	return ""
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
// session on box, in the multiplexer the box has it in. rules is the
// task's own harness: it is put on the box again as the session is
// continued, so without it Settings' would take its place.
func continueArgs(repo, box, rules string) []string {
	return append(tuiChildArgs("agent", "--repo", repo, "--box", box, "--continue"), agentArgsUnder(rules)...)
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

// showAdded puts the task just added on the Board before the file is read
// again, with the cursor on it, so that the enter the flash speaks of
// starts it and a Board longer than the screen scrolls to it, at the end
// of the file. A filter to one state hides a new task, which is todo, so
// it is lifted (the / filter is the pick's, cleared already).
func (m *tuiModel) showAdded(t *board.Task) {
	if m.boardTask(strconv.Itoa(t.ID)) == nil {
		m.tasks = append(m.tasks, t)
	}
	if m.boardOnly != "" && !boardShows(m.boardOnly, t, "") {
		m.boardOnly = ""
	}
	if top := m.top(); top.view == boardView {
		top.selected = strconv.Itoa(t.ID)
	}
}
