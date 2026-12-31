package cmd

import (
	"context"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// r on a done task whose agent is still there takes it up again, so its
// box isn't deleted, and what made it done before doesn't at once again.
func TestTUIBoardReopensADoneTask(t *testing.T) {
	useOnctlHome(t)
	withCloudProvider(t, "hetzner")
	before := time.Now().Add(-10 * time.Minute)
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "x", State: board.Done, Box: "web", Done: before})
	run := boxrun.Run{Box: "web", Status: "done", TaskDone: true, TaskDoneAt: before, Branches: []string{"b"}}
	withRuns(t, run)
	prev := githubPR
	t.Cleanup(func() { githubPR = prev })
	merged := before
	githubPR = func(context.Context, string, []string) (taskPR, error) {
		return taskPR{url: "https://github.com/o/r/pull/1", merged: true, mergedAt: merged, last: true}, nil
	}
	m := openBoard(t)
	poll := func() {
		m.prChecked = nil
		next, cmd := m.Update(tuiListMsg{resource: "runs", runs: []boxrun.Run{run}})
		m = deliver(t, next.(tuiModel), cmd)
	}

	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")})
	m = deliver(t, next.(tuiModel), cmd)
	assert.Contains(t, m.flash, "#1 is active again, web stays")
	poll()
	task := loadTasks(t, path)[0]
	require.Equal(t, board.Active, task.State, "the old merge and the old word don't count")
	assert.True(t, task.Done.IsZero())

	run.TaskDoneAt = time.Now().Add(time.Minute)
	poll()
	assert.Equal(t, board.Done, loadTasks(t, path)[0].State, "said again: done")
}
