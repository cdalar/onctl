package cmd

import (
	"fmt"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
	tea "github.com/charmbracelet/bubbletea"
)

// A done task's box isn't kept. What matters of the task is here or on
// the forge by then: its conversation, copied to this machine before the
// box goes (conversation.go), and its pull request. The Board deletes
// the box of a task that has been done for doneBoxKeep, while the tui is
// open -- it is what polls the boxes -- and says how long the box has
// left in the task's AGENT cell meanwhile. On this host's own microVMs
// the idle watch deletes it instead, with the tui open or not
// (idlewatchdone.go). The log (l, tuiboardlog.go)
// still shows the conversation, and enter on the task makes a new box
// that carries on with it.

// doneBoxKeep is how long a done task's box is kept when something on
// it is only there. One with nothing to lose goes at once (nothingToLose).
const doneBoxKeep = 30 * time.Minute

// nothingToLose reports whether the box r is of can be deleted without
// waiting: all of its project's work is committed and pushed, and nobody
// has a terminal open on it. False for a box that didn't answer.
func nothingToLose(r *boxrun.Run) bool {
	return r != nil && r.Err == "" && r.Pushed && !r.Attached
}

// doneBoxWord is the AGENT cell of a done task whose box is still there:
// how long the box has left, counted from since (zero: from now).
func doneBoxWord(since, now time.Time) string {
	if since.IsZero() {
		since = now
	}
	left := since.Add(doneBoxKeep).Sub(now)
	if left <= 0 {
		return "box going"
	}
	return fmt.Sprintf("rm in %dm", int((left+time.Minute-1)/time.Minute))
}

// deleteDoneBoxes deletes the box of each done task: at once when it has
// nothingToLose, else when the task has been done for doneBoxKeep. One
// whose agent is at work waits: its turn would be cut
// off and lost. A task done before the time was kept (an older onctl, or
// the file edited by hand) is done from now, which is written into it.
// A box whose deletion failed is left alone until the tui is started
// again: ctrl-d on :vms deletes it.
func (m *tuiModel) deleteDoneBoxes() tea.Cmd {
	if !m.loaded["vms"] || !m.loaded["runs"] {
		return nil
	}
	if watches(m.c.ID()) {
		return nil // the idle watch deletes them, with the tui open or not (idlewatchdone.go)
	}
	now := time.Now()
	var cmds []tea.Cmd
	for _, t := range m.tasks {
		if t.State != board.Done || t.Box == "" || m.vm(t.Box) == nil || m.doneDeleted[t.Box] {
			continue
		}
		if _, busy := m.pending[t.Box]; busy {
			continue
		}
		if t.Done.IsZero() {
			t.Done = now // the Board's copy too, so the next poll doesn't write it again
			id := t.ID
			cmds = append(cmds, func() tea.Msg {
				err := board.Change(boardPath(), id, func(t *board.Task) {
					if t.State == board.Done && t.Done.IsZero() {
						t.Done = now
					}
				})
				if err != nil {
					return tuiFlashMsg{text: fmt.Sprintf("writing when #%d got done on the Board: %v", id, err), isErr: true}
				}
				return nil
			})
			continue
		}
		r := findRun(m.runs, t.Box)
		if r != nil && r.Status == "working" {
			continue
		}
		why := fmt.Sprintf("has been done for %d minutes", int(doneBoxKeep.Minutes()))
		if now.Sub(t.Done) < doneBoxKeep {
			if !nothingToLose(r) {
				continue
			}
			why = "is done and all its work is pushed"
		}
		m.doneDeleted[t.Box] = true
		m.pending[t.Box] = "destroy"
		id, box, c := t.ID, t.Box, m.c
		cmds = append(cmds, func() tea.Msg {
			return tuiActionMsg{name: box, verb: "destroy", relist: "board", err: c.Destroy(box),
				result: fmt.Sprintf("deleted %s: #%d %s; its conversation is kept here (l shows it)", box, id, why)}
		})
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(append(cmds, m.spinIfBusy())...)
}
