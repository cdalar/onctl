package cmd

import (
	"testing"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/run/vm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// autoBoard is a Board of tasks on fc, on a machine with memMiB of memory
// and the fixture's boxes given none of it.
func autoBoard(t *testing.T, memMiB int64, tasks ...*board.Task) (tuiModel, string) {
	t.Helper()
	withAgentConfig(t)
	t.Setenv("HOME", t.TempDir())
	withCloudProvider(t, "fc")
	prevHost, prevMachine := hostProblems, readMachine
	hostProblems = func() []string { return nil }
	readMachine = func() vm.Machine { return vm.Machine{MemMiB: memMiB, DiskFreeMiB: 100 << 10} }
	t.Cleanup(func() { hostProblems, readMachine = prevHost, prevMachine })
	path := seedBoard(t, tasks...)
	return openBoard(t), path
}

// looked is what the look for a task to start finds, nil for nothing.
func looked(m tuiModel) *tuiAutoStartMsg {
	for _, msg := range runCmd(m.autoStart()) {
		if a, ok := msg.(tuiAutoStartMsg); ok {
			return &a
		}
	}
	return nil
}

func todoTask(id int) *board.Task {
	return &board.Task{ID: id, Repo: "o/r", Task: "fix", State: board.Todo}
}

// A todo task starts by itself once there is room, one at a time, and
// only once: a start that came back to todo mustn't be made for ever.
func TestTUIAutoStart(t *testing.T) {
	m, path := autoBoard(t, 64<<10, todoTask(1), todoTask(2))

	found := looked(m)
	require.NotNil(t, found)
	assert.Equal(t, 1, found.task.ID, "the file's order")

	next, cmd := m.Update(*found) // the start itself isn't run
	m = next.(tuiModel)
	require.NotNil(t, cmd)
	assert.Equal(t, board.Active, loadTasks(t, path)[0].State)
	assert.NotEmpty(t, loadTasks(t, path)[0].Box)
	assert.Nil(t, looked(m), "not while a start is under way")

	// It came back to todo, with no box.
	delete(m.pending, "#1")
	require.NoError(t, board.Change(path, 1, func(t *board.Task) { t.State, t.Box = board.Todo, "" }))
	found = looked(m)
	require.NotNil(t, found)
	assert.Equal(t, 2, found.task.ID, "not the one tried")
}

// A start that fails stops the rest until R.
func TestTUIAutoStartStopsOnFailure(t *testing.T) {
	m, _ := autoBoard(t, 64<<10, todoTask(1))
	next, _ := m.Update(tuiActionMsg{name: "#9", verb: "start", err: assert.AnError})
	m = next.(tuiModel)
	m.dialog = nil
	assert.Nil(t, looked(m))
	m, _ = press(t, m, "R")
	assert.NotNil(t, looked(m))
}

// Nothing starts without room for its box, nor on a provider whose boxes
// aren't on this machine, where a box is paid for.
func TestTUIAutoStartNeedsRoomHere(t *testing.T) {
	m, path := autoBoard(t, 1<<10, todoTask(1))
	assert.Nil(t, looked(m), "no room")

	readMachine = func() vm.Machine { return vm.Machine{MemMiB: 64 << 10, DiskFreeMiB: 100 << 10} }
	require.NotNil(t, looked(m))
	withCloudProvider(t, "hetzner")
	assert.Nil(t, looked(m), "a cloud")
	assert.Equal(t, board.Todo, loadTasks(t, path)[0].State)
}

// A second onctl that decided on a start before the first wrote its box
// mustn't make another.
func TestStartingTaskTakenMeanwhile(t *testing.T) {
	path := seedBoard(t, todoTask(1))
	require.NoError(t, startingTask(1, "", "first"))
	assert.Error(t, startingTask(1, "", "second"))
	assert.Equal(t, "first", loadTasks(t, path)[0].Box)
}
