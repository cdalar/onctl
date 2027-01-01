package cmd

import (
	"testing"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withRoom makes this host's room why ("" for enough) and counts the boxes
// it is asked about.
func withRoom(t *testing.T, why *string, beside *[]cloud.Vm) {
	t.Helper()
	prev := hostRoom
	hostRoom = func(running []cloud.Vm, _ string) string {
		if beside != nil {
			*beside = running
		}
		return *why
	}
	t.Cleanup(func() { hostRoom = prev })
}

// queueBoard is the Board on a provider that makes its boxes on this host,
// with tasks just added to it. The starts it returns are never run: each
// would be an `onctl agent`.
func queueBoard(t *testing.T, provider string, tasks ...*board.Task) (tuiModel, string) {
	t.Helper()
	path := seedBoard(t, tasks...)
	withCloudProvider(t, provider)
	prevHost := hostProblems
	hostProblems = func() []string { return nil }
	t.Cleanup(func() { hostProblems = prevHost })
	fakeRunBox(t)
	m := openBoard(t)
	for _, task := range loadTasks(t, path) {
		m.queueStart(task)
	}
	return m, path
}

// vmsListed is a fresh listing of the VMs arriving; its command, which
// would run `onctl agent`, is dropped.
func vmsListed(m tuiModel) tuiModel {
	next, _ := m.Update(tuiListMsg{resource: "vms", vms: m.vms})
	return next.(tuiModel)
}

// An added task starts by itself only while this host has room for its
// box: until then it stays todo and says it waits, and a box on its way
// counts against the room for the next.
func TestTUIBoardStartsAddedTasksWhenThereIsRoom(t *testing.T) {
	why := "no memory"
	var beside []cloud.Vm
	withRoom(t, &why, &beside)
	m, path := queueBoard(t, "fc",
		&board.Task{ID: 1, Repo: "o/r", Task: "first", State: board.Todo},
		&board.Task{ID: 2, Repo: "o/r", Task: "second", State: board.Todo})

	m = vmsListed(m)
	assert.Equal(t, board.Todo, loadTasks(t, path)[0].State)
	assert.Contains(t, m.rows()[0].cells[4], agentWaitsForRoom)
	assert.Contains(t, m.flash, "#1 starts when there's room: no memory")
	listed := len(beside)

	why = ""
	m = vmsListed(m)
	tasks := loadTasks(t, path)
	assert.Equal(t, board.Active, tasks[0].State)
	assert.Equal(t, board.Active, tasks[1].State)
	require.Len(t, beside, listed+1, "the first one's box, not listed yet, takes its memory")
	assert.Equal(t, tasks[0].Box, beside[listed].Name)
	assert.Empty(t, m.autoStart, "started once: a start that fails isn't tried again")
}

// A cloud bills for what starts, and has no room to wait for.
func TestTUIBoardDoesNotStartByItselfInACloud(t *testing.T) {
	why := ""
	withRoom(t, &why, nil)
	m, path := queueBoard(t, "hetzner", &board.Task{ID: 1, Repo: "o/r", Task: "t", State: board.Todo})
	vmsListed(m)
	assert.Equal(t, board.Todo, loadTasks(t, path)[0].State)
}

// Only the tasks added in this tui start by themselves: ones already on
// the Board, and one deleted while it waits, don't -- nor the next task to
// get its number.
func TestTUIBoardStartsOnlyWhatWasAdded(t *testing.T) {
	why := "no memory"
	withRoom(t, &why, nil)
	m, path := queueBoard(t, "fc", &board.Task{ID: 1, Repo: "o/r", Task: "added", State: board.Todo})

	m.top().selected = "1"
	m, _ = press(t, m, "ctrl+d")
	m, cmd := press(t, m, "y")
	m = deliver(t, m, cmd)
	require.Empty(t, loadTasks(t, path))
	assert.Empty(t, m.autoStart)

	require.NoError(t, board.Update(path, func(f *board.File) error {
		f.Tasks = []*board.Task{{ID: 1, Repo: "o/r", Task: "from the CLI", State: board.Todo}}
		return nil
	}))
	m = deliver(t, m, m.listTasks())
	why = ""
	vmsListed(m)
	assert.Equal(t, board.Todo, loadTasks(t, path)[0].State)
}

// n on this host's boxes queues the task it adds, and says so.
func TestTUIBoardAddQueuesTheStart(t *testing.T) {
	why := "no memory"
	withRoom(t, &why, nil)
	m, _ := queueBoard(t, "fc")
	next, cmd := m.addTask("o/r", "fix it")
	m = deliver(t, next.(tuiModel), cmd)
	assert.Contains(t, m.autoStart, 1)
}

// A task isn't started under a question or while its text is being typed:
// ctrl-d's would leave the box behind, and the agent would get the old text.
func TestTUIBoardAutoStartWaitsForYou(t *testing.T) {
	for _, key := range []string{"ctrl+d", "e"} {
		t.Run(key, func(t *testing.T) {
			why := ""
			withRoom(t, &why, nil)
			m, path := queueBoard(t, "fc", &board.Task{ID: 1, Repo: "o/r", Task: "added", State: board.Todo})
			m.top().selected = "1"
			m, _ = press(t, m, key)
			m = vmsListed(m)
			assert.Equal(t, board.Todo, loadTasks(t, path)[0].State)

			m, _ = press(t, m, "esc")
			vmsListed(m)
			assert.Equal(t, board.Active, loadTasks(t, path)[0].State)
		})
	}
}
