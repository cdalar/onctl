package cmd

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
	tea "github.com/charmbracelet/bubbletea"
)

// h on a task that has started: a harness is what an agent starts under,
// so the task gets it by moving to a new box. Its conversation is copied
// here, its box deleted, and a new box made under the new harness that
// carries on with the conversation (conversation.go) -- the way a task
// whose box is gone is opened, so there is one way a conversation goes
// from box to box, and nothing of the old harness is left behind. What
// the agent hadn't pushed is kept here with the conversation and put
// back on the new box (conversation.go); what is only on the box is
// looked for and said before anything is deleted, kept or not.

type (
	// tuiHarnessCheckMsg is what was found on a task's box before it is
	// moved to a new one under harness rules.
	tuiHarnessCheckMsg struct {
		id       int
		rules    string
		box      string
		unpushed string // what is only on the box, a line each; "" for nothing
		err      error  // why the box couldn't be looked at
	}
	// tuiHarnessMovedMsg is the task's old box deleted, or not.
	tuiHarnessMovedMsg struct {
		id  int
		box string
		err error
	}
)

// checkTaskBox copies the conversation on box, and its work, to this
// machine and says what in repo's clone there is only on the box. A
// variable for tests.
var checkTaskBox = func(box, repo string) (unpushed string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), conversationSaveTimeout)
	defer cancel()
	b := agentConn(ctx, box)
	if b == nil {
		return "", fmt.Errorf("%s can't be reached", box)
	}
	saveConversation(ctx, b)
	dirs, _ := boxrun.RepoDirs([]string{repo})
	out, err := b.Output(ctx, boxrun.UnpushedScript(dirs))
	return strings.TrimSpace(string(out)), err
}

// setTaskHarness is the harness typed for task id (h): written into the
// task. A task with no box gets it when it starts. One whose box is
// there is moved to a new box under it, after its box is looked at.
func (m tuiModel) setTaskHarness(id int, rules string) (tea.Model, tea.Cmd) {
	t := m.boardTask(strconv.Itoa(id))
	if t == nil {
		return m, m.fail("#%d isn't on the Board any more", id)
	}
	if t.Box == "" || !m.loaded["runs"] || howToOpen(t.Box, findRun(m.runs, t.Box), m.vm(t.Box) != nil) == openNewBox {
		// No box to move from: its next start is under it.
		return m, m.boardAct(id, "harness", func(f *board.File) error {
			t := f.Get(id)
			if t == nil {
				return fmt.Errorf("no task #%d on the Board", id)
			}
			t.Harness = rules
			return nil
		})
	}
	box, repo := t.Box, t.Repo
	// A box that isn't running is left as it is: asking it would resume
	// it. Its conversation is the one copied when its last turn ended.
	r := findRun(m.runs, box)
	running := r != nil && !r.Down() && r.Err == ""
	m.pending["#"+strconv.Itoa(id)] = "check"
	return m, tea.Batch(func() tea.Msg {
		msg := tuiHarnessCheckMsg{id: id, rules: rules, box: box}
		if !running {
			msg.err = fmt.Errorf("%s isn't running", box)
			return msg
		}
		msg.unpushed, msg.err = checkTaskBox(box, repo)
		return msg
	}, m.spinIfBusy(), m.say("looking at #%d's box before it moves to a new one", id))
}

// harnessWord is how a task's harness is said: its name, or that it is
// Settings'.
func harnessWord(rules string) string {
	if rules == "" {
		return "Settings' harness"
	}
	return rules
}

// askMoveTask asks, with what the check found, whether the task moves to
// a new box under its new harness. A task whose conversation isn't kept
// here doesn't: it would start over.
func (m tuiModel) askMoveTask(msg tuiHarnessCheckMsg) (tea.Model, tea.Cmd) {
	delete(m.pending, "#"+strconv.Itoa(msg.id))
	t := m.boardTask(strconv.Itoa(msg.id))
	if t == nil || t.Box != msg.box {
		return m, m.fail("#%d isn't on %s any more", msg.id, msg.box)
	}
	if savedConversation(msg.box) == "" {
		return m, m.fail("#%d's conversation couldn't be kept, so it stays on %s under the harness it has. ctrl-r starts it again from the beginning, under another", msg.id, msg.box)
	}
	body := []string{
		"Its conversation is kept, and its agent carries on with it on a new box.",
		msg.box + " is deleted.",
	}
	switch {
	case msg.err != nil:
		body = append(body, "", "What on it isn't pushed couldn't be looked for: it is lost with the box.")
	case msg.unpushed != "":
		if boxrun.HasWork(workDir(msg.box)) {
			body = append(body, "", "Not pushed; kept here, and put back on the new box:")
		} else {
			body = append(body, "", "Not pushed, and lost with the box:")
		}
		for _, l := range strings.Split(msg.unpushed, "\n") {
			body = append(body, "  "+l)
		}
	}
	if agent, _ := m.taskAgent(t); agent == "working" {
		body = append(body, "", "Its agent is at work: what it is in the middle of is cut off.")
	}
	id, rules, box := msg.id, msg.rules, msg.box
	m.ask(fmt.Sprintf("Move #%d to a new box under %s?", id, harnessWord(rules)), body, func(m tuiModel) (tea.Model, tea.Cmd) {
		if err := board.Change(boardPath(), id, func(t *board.Task) { t.Harness = rules }); err != nil {
			return m, m.fail("#%d: %v", id, err)
		}
		if t := m.boardTask(strconv.Itoa(id)); t != nil {
			t.Harness = rules // until the file is read again
		}
		c := m.c
		m.pending["#"+strconv.Itoa(id)] = "move"
		return m, tea.Batch(func() tea.Msg {
			return tuiHarnessMovedMsg{id: id, box: box, err: c.Destroy(box)}
		}, m.spinIfBusy())
	})
	return m, nil
}

// movedTask is the task's old box deleted: the task started on a new
// one, which carries on with the conversation kept from the old.
func (m tuiModel) movedTask(msg tuiHarnessMovedMsg) (tea.Model, tea.Cmd) {
	delete(m.pending, "#"+strconv.Itoa(msg.id))
	if msg.err != nil {
		return m, tea.Batch(m.fail("#%d: deleting %s: %v. It has its new harness in the file, and starts under it once that box is gone", msg.id, msg.box, msg.err), m.refresh())
	}
	t := m.boardTask(strconv.Itoa(msg.id))
	if t == nil || t.Box != msg.box {
		return m, m.fail("#%d isn't on %s any more", msg.id, msg.box)
	}
	forgetConn(msg.box)
	if m.saved == nil {
		m.saved = map[string]string{}
	}
	m.saved[msg.box] = savedConversation(msg.box)
	return m.startNewTaskTold(*t, "", movedTaskPrompt(t.Harness, boxrun.HasWork(workDir(msg.box))))
}

// movedTaskPrompt is what the agent of a task moved under harness rules
// is told on its new box: with workKept, that its branch and changes
// came along. Without it the agent, cut off in the middle of a turn,
// waits there to be spoken to, and the task stops.
func movedTaskPrompt(rules string, workKept bool) string {
	work := "and so is what wasn't pushed. "
	if workKept {
		work = "but your branch, with its unpushed commits and uncommitted changes, was put back on this box's clone. "
	}
	return "This task was moved to a new box, to work under another harness (" + harnessWord(rules) + "). " +
		"Your rules may have changed with it: go by the ones you have now. " +
		"The box you were on is deleted, so the commands that were running in the background there are gone, " + work +
		"Look at where things stand, then carry on with the task from where you were."
}
