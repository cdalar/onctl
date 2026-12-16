package cmd

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/backlog"
	"github.com/cdalar/onctl/pkg/controlplane"
	"github.com/cdalar/onctl/pkg/forge"
	boxrun "github.com/cdalar/onctl/pkg/run"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedBacklog fills the backlog file at path: #1 queued, #2 ready to
// merge, #3 needing you, #4 done.
func seedBacklog(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, backlog.Update(path, func(q *backlog.Backlog) error {
		now := time.Now()
		q.Add("o/r", "fix the bug\nwith detail", "", 0, now)
		it := q.Add("o/r", "bump Go", "", 2, now)
		it.State, it.PR, it.ReadySHA, it.Note = backlog.Active, 5, "abc1234def", "ready to merge"
		it = q.Add("o/web", "docs", "", 0, now)
		it.State, it.PR, it.Note = backlog.NeedsYou, 9, "CI fails (test) after 2 ci_fix runs"
		it = q.Add("o/r", "old", "", 0, now)
		it.State = backlog.Done
		return nil
	}))
}

// deliver runs cmd and feeds every message it produces back to the
// model, the way Bubble Tea would.
func deliver(t *testing.T, m tuiModel, cmd tea.Cmd) tuiModel {
	t.Helper()
	for _, msg := range runCmd(cmd) {
		switch msg.(type) {
		case tuiListMsg, tuiActionMsg:
			next, more := m.Update(msg)
			m = deliver(t, next.(tuiModel), more)
		}
	}
	return m
}

// boardForge is a forge where #5 passed CI at abc1234def and #9's checks
// are still running.
func boardForge() *mergeForge {
	return &mergeForge{prs: map[int]*forge.PR{
		5: {State: "OPEN", Mergeable: "MERGEABLE", Head: "abc1234def", Base: "main", Checks: "success"},
		9: {State: "OPEN", Mergeable: "MERGEABLE", Head: "999", Base: "main", Checks: "pending"},
	}}
}

// noSessions is a poll that finds no sessions: their poll is ssh, so the
// tests deliver the sessions they need themselves.
type noSessions struct{}

func (noSessions) List(context.Context) ([]boxrun.Run, error) { return nil, nil }

// openBoard is a model on the Board, listed: the tasks, then their pull
// requests.
func openBoard(t *testing.T) tuiModel {
	t.Helper()
	old, oldSrc := tuiFlashFor, runsSource
	tuiFlashFor = time.Millisecond
	runsSource = func() controlplane.Runs { return noSessions{} }
	t.Cleanup(func() { tuiFlashFor, runsSource = old, oldSrc })
	m := listed(t, tuiFixture(), 160, 40)
	return deliver(t, m, m.openView(boardView))
}

// The Board groups the open tasks by what they need, from the tasks
// themselves and their pull requests' checks on GitHub: #3 needs you (its
// note says why), #2's pull request passed CI so it is READY, #1 is
// queued. A done task isn't work any more. Nothing on it mentions a
// dispatcher: onctl only reads tasks.
func TestTUIBoardTasks(t *testing.T) {
	seedBacklog(t, stubBacklogHere(t, boardForge()))
	m := openBoard(t)
	assert.Equal(t, "g:NEEDS YOU t:3 g:READY t:2 g:QUEUED t:1", keys(m.rows()))
	rows := m.rows()
	assert.Equal(t, []string{"  #2 bump Go", "o/r", "CI passed", "#5", "-"}, rows[3].cells)
	assert.Equal(t, "  #1 fix the bug", rows[5].cells[0], "the task's first line")
	assert.Equal(t, "1 need you, 1 ready, 1 queued", m.tileCount(homeTile{view: boardView}))
	assert.NotContains(t, m.View(), "dispatch")

	// enter: the task's page, with the whole task.
	m.top().selected = "t:2"
	m, _ = press(t, m, "enter")
	assert.Equal(t, "#2", m.top().title)
	m.pop()

	// A heading does nothing.
	m.top().selected = "g:READY"
	for _, k := range []string{"enter", "a", "m", "r", "o", "y", "ctrl+d"} {
		mm, cmd := press(t, m, k)
		assert.Nil(t, cmd, k)
		assert.Nil(t, mm.dialog, k)
	}
}

// m merges only a READY pull request, asks first, and merges at the
// commit CI passed on -- a push since makes GitHub refuse it -- then the
// task is done.
func TestTUIBoardMerge(t *testing.T) {
	f := boardForge()
	path := stubBacklogHere(t, f)
	seedBacklog(t, path)
	m := openBoard(t)

	m.top().selected = "t:3" // needs you, CI running
	m, _ = press(t, m, "m")
	assert.True(t, m.flashErr)
	m = ack(t, m)
	assert.Empty(t, f.merged)

	m.top().selected = "t:2"
	m, _ = press(t, m, "m")
	require.NotNil(t, m.dialog, "merging asks first")
	m, cmd := press(t, m, "y")
	m = deliver(t, m, cmd)
	assert.Equal(t, []string{"o/r#5 squash abc1234def"}, f.merged)
	q, _ := backlog.Load(path)
	assert.Equal(t, backlog.Done, q.Item(2).State)
	assert.Equal(t, "g:NEEDS YOU t:3 g:QUEUED t:1", keys(m.rows()), "listed again after: the merged task is gone")
}

// A pull request's checks decide its group: failed or conflicting CI
// needs you, whatever the task's state says.
func TestTUIBoardFollowsCI(t *testing.T) {
	f := boardForge()
	seedBacklog(t, stubBacklogHere(t, f))
	f.prs[5].Checks, f.prs[5].Failed = "failure", []string{"test"}
	m := openBoard(t)
	assert.Equal(t, "g:NEEDS YOU t:2 t:3 g:QUEUED t:1", keys(m.rows()))
	assert.Contains(t, m.View(), "CI failed: test")
}

// ctrl-d on a task closes it (onctl backlog cancel), asking first.
func TestTUIBoardClose(t *testing.T) {
	path := stubBacklogHere(t, boardForge())
	seedBacklog(t, path)
	m := openBoard(t)
	m.top().selected = "t:1"

	m, _ = press(t, m, "ctrl+d")
	require.NotNil(t, m.dialog)
	m, _ = press(t, m, "esc")
	q, _ := backlog.Load(path)
	assert.Equal(t, backlog.Queued, q.Item(1).State)
	m, _ = press(t, m, "ctrl+d")
	m, cmd := press(t, m, "y")
	_ = deliver(t, m, cmd)
	q, _ = backlog.Load(path)
	assert.Equal(t, backlog.Cancelled, q.Item(1).State)
}

// n with no active project picks the repo on :repos (enter), asks for
// the task there and comes back to the Board with it queued.
func TestTUIBoardAdd(t *testing.T) {
	path := stubBacklogHere(t, &mergeForge{})
	m := openBoard(t)
	assert.Contains(t, m.View(), "Press n to add a task")
	m.repos = []ghRepo{{FullName: "o/r"}}
	m.loaded["repos"] = true

	m, _ = press(t, m, "n")
	require.Equal(t, reposView, m.top().view)
	m, _ = press(t, m, "enter")
	require.True(t, m.tasking)
	assert.Equal(t, taskForBacklog, m.taskFor)
	m = typeIn(t, m, "add a README")
	assert.Contains(t, m.View(), "New task on o/r")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)

	assert.Equal(t, boardView, m.top().view, "back on the Board")
	assert.Contains(t, m.flash, "queued #1 on o/r")
	q, _ := backlog.Load(path)
	require.Len(t, q.Items, 1)
	assert.Equal(t, "add a README", q.Items[0].Goal)
	assert.Equal(t, "g:QUEUED t:1", keys(m.rows()))
	m.filter.SetValue("README")
	assert.Equal(t, "t:1", keys(m.rows()), "/ narrows the rows")
}

// a on a queued task starts a session you're attached to, with the task
// as its first message -- never a detached -p -- on a new box the task
// is marked working on, so the Board shows the two as one row. Nothing
// else starts a session: a on a task that isn't queued says so.
func TestTUIBoardPickUp(t *testing.T) {
	path := stubBacklogHere(t, boardForge())
	seedBacklog(t, path)
	withCloudProvider(t, "hetzner")
	dir := t.TempDir()
	prevReg := boxrun.RegistryPath
	t.Cleanup(func() { boxrun.RegistryPath = prevReg })
	boxrun.RegistryPath = func() (string, error) { return filepath.Join(dir, "agents.json"), nil }
	m := openBoard(t)

	m.top().selected = "t:2"
	m, _ = press(t, m, "a")
	assert.True(t, m.flashErr, "a ready task isn't picked up again")
	m = ack(t, m)

	m.top().selected = "t:1"
	m, cmd := press(t, m, "a")
	require.NotNil(t, cmd, "onctl agent, in the foreground")
	q, _ := backlog.Load(path)
	it := q.Item(1)
	assert.Equal(t, backlog.Active, it.State)
	require.Len(t, it.Runs, 1)
	box := it.Runs[0].Box
	assert.True(t, strings.HasPrefix(box, "r-fix-bug-"), box)
	assert.Equal(t, "o/r", boxrun.ReadRegistry()[box])

	// Its session shows up on the next poll: one row, the task's.
	m = deliver(t, m, m.list("backlog"))
	next, _ := m.Update(tuiListMsg{resource: "runs", runs: []boxrun.Run{{Box: box, Repo: "o/r", Status: "working"}}})
	m = next.(tuiModel)
	assert.Equal(t, "g:NEEDS YOU t:3 g:READY t:2 g:WORKING t:1", keys(m.rows()))
	assert.Contains(t, m.View(), box)
}

// The tasks are listed again on the tui's tick only while the Board
// shows, and at most every backlogRefreshEvery: on issues, a listing is
// a call per item to GitHub.
func TestTUIBoardRefreshPace(t *testing.T) {
	stubBacklogHere(t, &mergeForge{})
	m := openBoard(t)
	m.refresh()
	assert.False(t, m.loading["backlog"], "just listed")
	m.backlogAt = time.Now().Add(-backlogRefreshEvery)
	m.refresh()
	assert.True(t, m.loading["backlog"])

	m = openBoard(t)
	m.backlogAt = time.Time{}
	m.openView(vmsView)
	m.refresh()
	assert.False(t, m.loading["backlog"], "not while another view shows")
}

// A session the Board starts is one you're attached to: the agent's own
// screen with the task as its first message, never a detached run; in
// herdr, so its status shows; on its own new box; with Settings' agent.
func TestSessionArgs(t *testing.T) {
	withAgentConfig(t)
	t.Setenv(envTUIAgent, agentOpenCode)
	args := sessionArgs("o/r", "r-fix-1a2b", "fix the bug", "--pr", "7")
	line := strings.Join(args, " ")
	assert.NotContains(t, args, "--detach")
	assert.NotContains(t, args, "-p")
	assert.Contains(t, line, "agent --repo o/r --pr 7")
	assert.Contains(t, line, "--box r-fix-1a2b --mux herdr --prompt fix the bug"+boxrun.PRInstruction)
	assert.Contains(t, line, "--agent opencode")
}
