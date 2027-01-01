package cmd

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A done task's box isn't kept: 30 minutes after the task got done the
// Board deletes it, once, and says so. Not before the time is up, and
// not while its agent is still at work (the turn would be lost). A task
// done before the time was kept is done from when the Board sees it,
// which is written into the file, so its box goes 30 minutes from then
// and not at once. A box the provider no longer lists needs nothing.
func TestTUIBoardDeletesADoneTasksBox(t *testing.T) {
	useOnctlHome(t)
	withCloudProvider(t, "hetzner")
	reg := t.TempDir()
	prevReg, prevDestroy := boxrun.RegistryPath, beforeDestroy
	t.Cleanup(func() { boxrun.RegistryPath, beforeDestroy = prevReg, prevDestroy })
	boxrun.RegistryPath = func() (string, error) { return filepath.Join(reg, "agents.json"), nil }
	beforeDestroy = func(string) {} // the audit and the copy of the conversation: this box isn't real
	now := time.Now()
	path := seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "done a while ago", State: board.Done, Box: "web", Done: now.Add(-31 * time.Minute)},
		&board.Task{ID: 2, Repo: "o/r", Task: "done just now", State: board.Done, Box: "db", Done: now.Add(-5 * time.Minute)},
		&board.Task{ID: 3, Repo: "o/r", Task: "done, agent still at it", State: board.Done, Box: "booting", Done: now.Add(-31 * time.Minute)},
		&board.Task{ID: 4, Repo: "o/r", Task: "done before the time was kept", State: board.Done, Box: "powered-off"},
		&board.Task{ID: 5, Repo: "o/r", Task: "done, box gone", State: board.Done, Box: "gone", Done: now.Add(-31 * time.Minute)},
		&board.Task{ID: 6, Repo: "o/r", Task: "doing", State: board.Active, Box: "old-paused"},
	)
	withRuns(t,
		boxrun.Run{Box: "web", Status: "done"},
		boxrun.Run{Box: "booting", Status: "working"},
	)
	m := openBoard(t)
	f := m.c.Provider().(*tuiFakeProvider)
	assert.Equal(t, []string{"destroy web"}, f.calls, "the one done for long enough, whose agent has stopped")
	assert.Contains(t, m.flash, "deleted web: #1 has been done for 30 minutes")
	assert.Contains(t, m.flash, "l shows it")
	assert.Equal(t, "rm in 25m", m.rows()[1].cells[4], "#2's box: how long it has left")
	assert.Equal(t, "rm in 30m", m.rows()[3].cells[4], "#4's: from now")
	assert.Equal(t, "-", m.rows()[4].cells[4], "#5's box is gone: nothing to say")

	tasks := loadTasks(t, path)
	assert.False(t, tasks[3].Done.IsZero(), "#4 is done from now, in the file")
	assert.WithinDuration(t, now, tasks[3].Done, time.Minute)

	// Another poll: web is still listed (the fake lists what it had),
	// but it isn't destroyed twice.
	next, more := m.Update(tuiListMsg{resource: "runs", runs: []boxrun.Run{{Box: "booting", Status: "working"}}})
	m = deliver(t, next.(tuiModel), more)
	assert.Equal(t, []string{"destroy web"}, f.calls)
}

// The Board follows the same rule where it is the one that deletes: a
// done task's box with all its work pushed goes at once, and says why;
// one with work only on the box keeps its 30 minutes.
func TestTUIBoardDeletesAPushedDoneBoxAtOnce(t *testing.T) {
	useOnctlHome(t)
	withCloudProvider(t, "hetzner")
	reg := t.TempDir()
	prevReg, prevDestroy := boxrun.RegistryPath, beforeDestroy
	t.Cleanup(func() { boxrun.RegistryPath, beforeDestroy = prevReg, prevDestroy })
	boxrun.RegistryPath = func() (string, error) { return filepath.Join(reg, "agents.json"), nil }
	beforeDestroy = func(string) {}
	just := time.Now().Add(-time.Minute)
	seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "done, pushed", State: board.Done, Box: "web", Done: just},
		&board.Task{ID: 2, Repo: "o/r", Task: "done, not pushed", State: board.Done, Box: "db", Done: just},
	)
	withRuns(t,
		boxrun.Run{Box: "web", Status: "done", Pushed: true},
		boxrun.Run{Box: "db", Status: "done"},
	)
	m := openBoard(t)
	f := m.c.Provider().(*tuiFakeProvider)
	assert.Equal(t, []string{"destroy web"}, f.calls)
	assert.Contains(t, m.flash, "deleted web: #1 is done and all its work is pushed")
	assert.Equal(t, "rm in 29m", m.rows()[1].cells[4], "#2's box keeps its time")
}

// The box's time starts when the task gets done, whichever way: the
// agent's word, a merged pull request, or onctl board done.
func TestTUIBoardDoneTimeIsWritten(t *testing.T) {
	path := seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "said done", State: board.Active, Box: "r-a"},
	)
	m := openBoard(t)
	next, more := m.Update(tuiListMsg{resource: "runs", runs: []boxrun.Run{{Box: "r-a", Status: "done", TaskDone: true}}})
	deliver(t, next.(tuiModel), more)
	tasks := loadTasks(t, path)
	require.Equal(t, board.Done, tasks[0].State)
	assert.WithinDuration(t, time.Now(), tasks[0].Done, time.Minute)

	require.NoError(t, boardDoneCmd.RunE(boardDoneCmd, []string{"1"}))
	assert.WithinDuration(t, time.Now(), loadTasks(t, path)[0].Done, time.Minute)
}

// On this host's own microVMs the idle watch deletes done boxes, with
// the tui open or not: two deleting the same box would have one fail.
func TestTUIBoardLeavesDoneBoxesToTheWatch(t *testing.T) {
	useOnctlHome(t)
	withCloudProvider(t, "ac")
	seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "done a while ago", State: board.Done, Box: "web", Done: time.Now().Add(-31 * time.Minute)})
	withRuns(t, boxrun.Run{Box: "web", Status: "done"})
	m := openBoard(t)
	assert.Empty(t, m.c.Provider().(*tuiFakeProvider).calls)
	assert.Equal(t, "box going", m.rows()[0].cells[4], "the Board still says so")
}

// A tui.Cmd that has nothing to do is nil, so a Board with nothing
// done costs nothing on each poll.
func TestDeleteDoneBoxesIdle(t *testing.T) {
	seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "x", State: board.Active, Box: "web"})
	m := openBoard(t)
	var cmd tea.Cmd = m.deleteDoneBoxes()
	assert.Nil(t, cmd)
}

func TestDoneBoxWord(t *testing.T) {
	now := time.Date(2026, 12, 30, 18, 0, 0, 0, time.UTC)
	assert.Equal(t, "rm in 30m", doneBoxWord(time.Time{}, now), "no time kept: from now")
	assert.Equal(t, "rm in 18m", doneBoxWord(now.Add(-12*time.Minute), now))
	assert.Equal(t, "rm in 1m", doneBoxWord(now.Add(-29*time.Minute-30*time.Second), now), "rounded up: it isn't gone yet")
	assert.Equal(t, "box going", doneBoxWord(now.Add(-31*time.Minute), now))
}
