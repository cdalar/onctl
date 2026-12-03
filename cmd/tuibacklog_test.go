package cmd

import (
	"strings"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/backlog"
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

// openBacklog is a model on :backlog, listed.
func openBacklog(t *testing.T) tuiModel {
	t.Helper()
	withTUIRepo(t, "")
	old := tuiFlashFor
	tuiFlashFor = time.Millisecond
	t.Cleanup(func() { tuiFlashFor = old })
	m := listed(t, tuiFixture(), 160, 40)
	return deliver(t, m, m.openView(backlogView))
}

// :backlog is `onctl backlog`: the open items in the order dispatch
// takes them (active, needs you, queued), a ready one shown as yours to
// merge -- done ones aren't work any more.
func TestTUIBacklogLists(t *testing.T) {
	seedBacklog(t, stubBacklogHere(t, &mergeForge{}))
	m := openBacklog(t)
	assert.Equal(t, "2 3 1", keys(m.rows()))
	rows := m.rows()
	assert.Equal(t, []string{"2", "2", "o/r", "ready", "-", "#5 ready", "ready to merge", "bump Go"}, rows[0].cells)
	assert.Equal(t, "fix the bug", rows[2].cells[7], "the task's first line")
	assert.Equal(t, "3 open, 1 ready, 1 need you", m.tileCount(homeTile{view: backlogView}))
	assert.Contains(t, m.flash, "nothing is running the backlog", "said when it opens: without a dispatch nothing moves")
	assert.Contains(t, m.View(), "bump Go")

	// enter: the item's page, with the whole task.
	m, _ = press(t, m, "enter")
	assert.Equal(t, "#2", m.top().title)
	assert.Contains(t, strings.Join(m.top().lines, "\n"), "ready to merge at abc1234")
}

// m merges only a ready item, asks first, and merges at the commit CI
// passed on -- the same guarantee as onctl backlog merge.
func TestTUIBacklogMerge(t *testing.T) {
	f := &mergeForge{}
	path := stubBacklogHere(t, f)
	seedBacklog(t, path)
	m := openBacklog(t)

	m, _ = press(t, m, "j") // #3, not ready
	m, _ = press(t, m, "m")
	m = ack(t, m)
	assert.Empty(t, f.merged)

	m, _ = press(t, m, "k") // #2, ready
	m, _ = press(t, m, "m")
	require.NotNil(t, m.dialog, "merging asks first")
	m, cmd := press(t, m, "y")
	m = deliver(t, m, cmd)
	assert.Equal(t, []string{"o/r#5 squash abc1234def"}, f.merged)
	q, _ := backlog.Load(path)
	assert.Equal(t, backlog.Done, q.Item(2).State)
	assert.Equal(t, "3 1", keys(m.rows()), "listed again after: the merged item is gone")
}

// c, x and r are onctl backlog change, cancel and retry on the row's item.
func TestTUIBacklogChangeCancelRetry(t *testing.T) {
	path := stubBacklogHere(t, &mergeForge{})
	seedBacklog(t, path)
	m := openBacklog(t)

	// c on #2: the prompt, then the request on its PR.
	m, _ = press(t, m, "c")
	require.True(t, m.tasking)
	m = typeIn(t, m, "rename it")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	q, _ := backlog.Load(path)
	assert.Equal(t, "rename it", q.Item(2).Change)

	// r on #3, which needs you: active again.
	m, _ = press(t, m, "j")
	m, cmd = press(t, m, "r")
	m = deliver(t, m, cmd)
	q, _ = backlog.Load(path)
	assert.Equal(t, backlog.Active, q.Item(3).State)

	// c on #1, which has no PR: refused before the prompt.
	m.top().selected = "1"
	m, _ = press(t, m, "c")
	assert.False(t, m.tasking)
	m = ack(t, m)

	// x asks first; esc keeps it.
	m, _ = press(t, m, "x")
	require.NotNil(t, m.dialog)
	m, _ = press(t, m, "esc")
	q, _ = backlog.Load(path)
	assert.Equal(t, backlog.Queued, q.Item(1).State)
	m, _ = press(t, m, "x")
	m, cmd = press(t, m, "y")
	deliver(t, m, cmd)
	q, _ = backlog.Load(path)
	assert.Equal(t, backlog.Cancelled, q.Item(1).State)
}

// n asks for a task on the active repo straight away -- you work on one
// repo for a while, so it isn't picked again for every task.
func TestTUIBacklogAdd(t *testing.T) {
	path := stubBacklogHere(t, &mergeForge{})
	m := openBacklog(t)
	assert.Contains(t, m.View(), "Press n to add a task")
	m.activeRepo = "o/r"

	m, _ = press(t, m, "n")
	require.Equal(t, backlogView, m.top().view, "no :repos detour")
	require.True(t, m.tasking)
	assert.Equal(t, taskForBacklog, m.taskFor)
	m = typeIn(t, m, "add a README")
	// A dialog, like a's which-box question, not a line above the table.
	assert.Contains(t, m.View(), "New backlog task on o/r")
	assert.Contains(t, m.View(), "add a README")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)

	assert.Equal(t, backlogView, m.top().view, "back on :backlog")
	assert.Contains(t, m.flash, "queued #1 on o/r; nothing is running the backlog")
	q, _ := backlog.Load(path)
	require.Len(t, q.Items, 1)
	assert.Equal(t, "add a README", q.Items[0].Goal)
	assert.Equal(t, "1", keys(m.rows()))
}

// :backlog is the active repo's: the other repos' items are hidden (the
// title says whose it shows), 0 shows every repo's and back. Dispatch
// still runs them all; only the view is the repo's.
func TestTUIBacklogActiveRepo(t *testing.T) {
	seedBacklog(t, stubBacklogHere(t, &mergeForge{}))
	m := openBacklog(t)
	assert.Equal(t, "2 3 1", keys(m.rows()), "no active repo: every repo's")
	assert.Contains(t, m.View(), "Backlog(all repos,")

	m.activeRepo = "o/r"
	assert.Equal(t, "2 1", keys(m.rows()), "o/web's #3 is hidden")
	assert.Contains(t, m.View(), "Backlog(o/r,")
	m, _ = press(t, m, "0")
	assert.Equal(t, "2 3 1", keys(m.rows()))
	assert.Contains(t, m.View(), "Backlog(all repos,")
	m, _ = press(t, m, "0")
	assert.Equal(t, "2 1", keys(m.rows()))

	// A repo with nothing queued says so, and how to see the rest.
	m.activeRepo = "o/empty"
	assert.Contains(t, m.View(), "No tasks on o/empty. Press n to add one, 0 for every repo's.")
}

// The backlog is listed again on the tui's tick only while it shows, and
// at most every backlogRefreshEvery: on issues, a listing is a call per
// item to GitHub.
func TestTUIBacklogRefreshPace(t *testing.T) {
	stubBacklogHere(t, &mergeForge{})
	m := openBacklog(t)
	m.refresh()
	assert.False(t, m.loading["backlog"], "just listed")
	m.backlogAt = time.Now().Add(-backlogRefreshEvery)
	m.refresh()
	assert.True(t, m.loading["backlog"])

	m = openBacklog(t)
	m.backlogAt = time.Time{}
	m.openView(vmsView)
	m.refresh()
	assert.False(t, m.loading["backlog"], "not while another view shows")
}
