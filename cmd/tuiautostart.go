package cmd

import (
	"fmt"
	"maps"
	"slices"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/run/vm"
	tea "github.com/charmbracelet/bubbletea"
)

// A todo task starts by itself, as s would start it, when this machine
// has room for its box: on fc, ch and ac only, as elsewhere there is no
// host to have room and a box is paid for. The Board looks each time it
// has listed the boxes or the file, so in whichever view is showing,
// while the tui is open. One at a time: the box of a start under way
// isn't listed yet to be counted.
//
// A task gets one such try for as long as the tui runs, and a start that
// fails stops them all until R: a host or a setting that fails every
// start mustn't work through the whole Board.

// tuiAutoStartMsg is the task there is room to start.
type tuiAutoStartMsg struct{ task board.Task }

// mayAutoStart says whether a task may be started by itself now. Not
// while something is being typed or picked, which may be about the task.
func (m *tuiModel) mayAutoStart() bool {
	if m.picking || !sizedInVCPUs(cloudProvider) || m.autoHalted || !m.loaded["vms"] || len(m.hostProblems) > 0 {
		return false
	}
	if m.tasking || m.dialog != nil || m.create != nil || m.restartForm != nil {
		return false
	}
	if v := m.top().view; v == imagePickView || v == harnessPickView {
		return false
	}
	return !slices.Contains(slices.Collect(maps.Values(m.pending)), "start")
}

// autoStart looks, behind the screen, for the first todo task not tried
// yet and for room for its box, by the rule a new box waits on (room.go).
func (m *tuiModel) autoStart() tea.Cmd {
	if !m.mayAutoStart() {
		return nil
	}
	c, tried := m.c, maps.Clone(m.autoTried)
	return func() tea.Msg {
		f, err := loadBoard()
		if err != nil {
			return nil // the Board's own listing says it
		}
		i := slices.IndexFunc(f.Tasks, func(t *board.Task) bool {
			return t.State == board.Todo && t.Box == "" && !tried[t.ID]
		})
		if i < 0 {
			return nil
		}
		running, err := runningBoxes(c)
		if err != nil {
			return nil // as the VMs' listing does
		}
		_, boxMiB := agentBoxSize()
		if more, _, _ := vm.Fit(readMachine(), running, boxMiB); more == 0 {
			return nil
		}
		return tuiAutoStartMsg{task: *f.Tasks[i]}
	}
}

// gotAutoStart starts the task, unless things changed while it was
// looked for.
func (m tuiModel) gotAutoStart(t board.Task) (tea.Model, tea.Cmd) {
	if !m.mayAutoStart() || m.autoTried[t.ID] || m.pending[fmt.Sprintf("#%d", t.ID)] != "" {
		return m, nil
	}
	return m.startNewTask(t, "")
}
