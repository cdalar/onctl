package cmd

import (
	"strconv"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/cdalar/onctl/pkg/run/vm"
	tea "github.com/charmbracelet/bubbletea"
)

// A task added with n starts by itself, as s starts it, once this host has
// room for its box: at once, or when a box is deleted or paused. Only where
// boxes are made on this machine (fc, ch, ac) -- a cloud has no room to
// wait for, and bills for what starts. Only the tasks added while this tui
// is open: the ones already on the Board, and one whose start failed, wait
// for you.

// queuedStart is a task waiting to start by itself.
type queuedStart struct {
	created time.Time // the task's: its number is used again after a delete
	why     string    // what this host lacks for it, "" when not looked at
}

// agentWaitsForRoom is the AGENT cell of a task that starts once this host
// has room.
const agentWaitsForRoom = "waiting for room"

// hostRoom is vm.Room: why this host has no room for one more box, "" when
// it has. A variable for tests.
var hostRoom = vm.Room

// autoStarts says whether an added task starts by itself.
func autoStarts() bool { return sizedInVCPUs(cloudProvider) }

// queueStart has t, just added, start once there's room.
func (m *tuiModel) queueStart(t *board.Task) {
	if autoStarts() {
		m.autoStart[t.ID] = queuedStart{created: t.Created}
	}
}

// waitsForRoom says whether t is queued and this host had no room for it.
func (m *tuiModel) waitsForRoom(t *board.Task) bool {
	q, ok := m.autoStart[t.ID]
	return ok && q.why != "" && q.created.Equal(t.Created) && t.State == board.Todo
}

// startQueued starts the queued tasks this host has room for, in the
// Board's order. It runs on a fresh listing of the VMs.
func (m *tuiModel) startQueued() tea.Cmd {
	// An open question waits too: ctrl-d's says what it deletes, and a box
	// made under it would be left behind.
	if len(m.autoStart) == 0 || !autoStarts() || len(m.hostProblems) > 0 || m.dialog != nil {
		return nil
	}
	size := boxSize("", false)
	running := m.vms[:0:0]
	for _, v := range m.vms {
		if !m.c.IsDead(v) && vmStateRank(v.Status) != 1 { // paused takes no memory
			running = append(running, v)
		}
	}
	// A box on its way isn't listed yet, and takes its memory all the same.
	for _, t := range m.tasks {
		if _, _, busy := m.taskPending(t); busy && t.Box != "" && m.vm(t.Box) == nil {
			running = append(running, newBoxVM(t.Box, size))
		}
	}
	var cmds []tea.Cmd
	for _, t := range m.tasks {
		q, ok := m.autoStart[t.ID]
		if !ok || !q.created.Equal(t.Created) {
			continue
		}
		if t.State != board.Todo || t.Box != "" {
			delete(m.autoStart, t.ID)
			continue
		}
		// One whose text is being edited, or whose image or harness is being
		// picked, waits for that.
		editing := m.tasking && m.taskFor == taskForEdit && m.taskRepo == strconv.Itoa(t.ID)
		if v := m.top().view; editing || (v == imagePickView && m.imageFor == t.ID) || (v == harnessPickView && m.harnessFor == t.ID) {
			continue
		}
		if why := hostRoom(running, size); why != "" {
			if why != q.why {
				q.why = why
				m.autoStart[t.ID] = q
				cmds = append(cmds, m.say("#%d starts when there's room: %s", t.ID, why))
			}
			break // in order: a later one doesn't take its place
		}
		delete(m.autoStart, t.ID) // tried once, however it ends
		next, cmd := m.startNewTask(*t, "")
		*m = next.(tuiModel)
		cmds = append(cmds, cmd)
		if t.Box != "" {
			running = append(running, newBoxVM(t.Box, size))
		}
	}
	return tea.Batch(cmds...)
}

// newBoxVM is a task's box before the provider lists it.
func newBoxVM(name, size string) cloud.Vm {
	return cloud.Vm{Name: name, Type: size, Status: "running"}
}
