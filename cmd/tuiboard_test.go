package cmd

import (
	"context"
	"errors"
	"os/exec"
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
	oldSrc := runsSource
	runsSource = func() controlplane.Runs { return noSessions{} }
	t.Cleanup(func() { runsSource = oldSrc })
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

	// The cursor never rests on a group's heading, which has nothing to
	// act on: it opens on the first task and steps over the headings.
	m.top().selected = ""
	at := func(m tuiModel) string { return m.currentRow().key }
	assert.Equal(t, "t:3", at(m), "opens on the first task, not NEEDS YOU")
	for _, step := range []struct{ key, want string }{
		{"j", "t:2"}, {"j", "t:1"}, {"j", "t:1"}, {"k", "t:2"}, {"k", "t:3"}, {"k", "t:3"},
	} {
		m, _ = press(t, m, step.key)
		assert.Equal(t, step.want, at(m), step.key)
	}
	m.moveTo(true)
	assert.Equal(t, "t:1", at(m), "end")
	m.moveTo(false)
	assert.Equal(t, "t:3", at(m), "home: not the NEEDS YOU above it")
	m.move(3)
	assert.Equal(t, "t:1", at(m), "page down")
	m.move(-4)
	assert.Equal(t, "t:3", at(m), "page up, past the top")
	m.top().selected = "g:READY" // a heading's key, as from an old selection
	assert.Equal(t, "t:2", at(m), "moved off the heading, to its first task")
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

// A long description gets a title, and the Board shows only that: the
// goal is the title, a blank line, then the description as typed, which
// is what the agent is given.
func TestTUIBoardAddTitle(t *testing.T) {
	path := stubBacklogHere(t, &mergeForge{})
	withTitleModel(t, "Fix Escape in provider selection", nil)
	m := openBoard(t)
	m.repos = []ghRepo{{FullName: "o/r"}}
	m.loaded["repos"] = true
	desc := "after entering the settings. inside the provider selection, pressing escape should return me to the main settings page"

	m, _ = press(t, m, "n")
	m, _ = press(t, m, "enter")
	m = typeIn(t, m, desc)
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)

	q, _ := backlog.Load(path)
	require.Len(t, q.Items, 1)
	assert.Equal(t, "Fix Escape in provider selection\n\n"+desc, q.Items[0].Goal)
	v := m.View()
	assert.Contains(t, v, "#1 Fix Escape in provider selection")
	assert.NotContains(t, v, "pressing escape", "the description isn't on the Board")
}

// A task added while the Board's first listing is still out shows up
// when that listing is back, without R: the listing may have read the
// tasks from before the add, so it's done again.
func TestTUIBoardAddWhileListing(t *testing.T) {
	stubBacklogHere(t, &mergeForge{})
	m := openBoard(t)
	m.repos = []ghRepo{{FullName: "o/r"}}
	m.loaded["repos"] = true

	m.loading["backlog"] = true // the Board's listing, from before the add
	m, _ = press(t, m, "n")
	m, _ = press(t, m, "enter")
	m = typeIn(t, m, "add a README")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Contains(t, m.flash, "queued #1 on o/r")

	next, more := m.Update(tuiListMsg{resource: "backlog"}) // read before the add: empty
	m = deliver(t, next.(tuiModel), more)
	assert.Equal(t, "g:QUEUED t:1", keys(m.rows()))
}

// stubOnctl stands in for the onctl a starts in the background: it
// records the command lines, and fails with stderr when that isn't "".
func stubOnctl(t *testing.T, stderr string) *[][]string {
	t.Helper()
	var ran [][]string
	prev := backgroundOnctl
	t.Cleanup(func() { backgroundOnctl = prev })
	backgroundOnctl = func(args []string) (*exec.Cmd, error) {
		ran = append(ran, args)
		if stderr != "" {
			return exec.Command("sh", "-c", "echo \"$0\" >&2; exit 1", stderr), nil
		}
		return exec.Command("true"), nil
	}
	return &ran
}

// deliverStart is deliver for a's commands: every message, the start's
// end too, which deliver leaves out.
func deliverStart(t *testing.T, m tuiModel, cmd tea.Cmd) tuiModel {
	t.Helper()
	for _, msg := range runCmd(cmd) {
		next, more := m.Update(msg)
		m = deliver(t, next.(tuiModel), more)
	}
	return m
}

// While a session starts, its row is under WORKING, saying how far the
// start has got -- its last line of output -- not under NEEDS YOU as a
// session that's gone; the box it's being made on is in BOX. L shows the
// whole start log, as it comes, and still after the start ends.
func TestTUIBoardStartProgress(t *testing.T) {
	prev := backgroundOnctl
	t.Cleanup(func() { backgroundOnctl = prev })
	backgroundOnctl = func([]string) (*exec.Cmd, error) {
		return exec.Command("sh", "-c", "echo making the box; echo cloning o/r"), nil
	}
	path := stubBacklogHere(t, boardForge())
	seedBacklog(t, path)
	withCloudProvider(t, "hetzner")
	dir := t.TempDir()
	prevReg := boxrun.RegistryPath
	t.Cleanup(func() { boxrun.RegistryPath = prevReg })
	boxrun.RegistryPath = func() (string, error) { return filepath.Join(dir, "agents.json"), nil }
	m := openBoard(t)

	m.top().selected = "t:1"
	m, cmd := press(t, m, "a")
	var done tea.Msg
	for _, msg := range runCmd(cmd) { // the start has printed; its end isn't in yet
		if _, ok := msg.(tuiClaudeDoneMsg); ok {
			done = msg
			continue
		}
		next, more := m.Update(msg)
		m = deliver(t, next.(tuiModel), more)
	}
	require.NotNil(t, done)
	var row tableRow
	for _, r := range m.rows() {
		if r.key == "t:1" {
			row = r
		}
	}
	assert.Equal(t, "starting: cloning o/r", row.cells[2])
	assert.True(t, strings.HasPrefix(row.cells[4], "r-fix-bug-"), "the box it's made on: %q", row.cells[4])
	assert.Contains(t, keys(m.rows()), "g:WORKING t:1")

	m, _ = press(t, m, "L")
	assert.Equal(t, []string{"making the box", "cloning o/r", "", "… still starting"}, m.top().lines)
	m.pop()

	next, more := m.Update(done)
	m = deliver(t, next.(tuiModel), more)
	m.top().selected = "t:1"
	m, _ = press(t, m, "L")
	assert.Equal(t, []string{"making the box", "cloning o/r"}, m.top().lines, "kept after the start")
}

// a on a queued task starts its session without you -- the agent in
// herdr on a new box, the task as its first message -- and you stay on
// the Board: enter on the row attaches, to watch or talk to it, whenever
// you like. The task is marked working on that box, so the Board shows
// the two as one row. Nothing else starts a session: a on a task that
// isn't queued says so.
func TestTUIBoardPickUp(t *testing.T) {
	ran := stubOnctl(t, "")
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
	require.NotNil(t, cmd, "onctl agent, in the background")
	assert.Equal(t, boardView, m.top().view, "you stay on the Board")
	q, _ := backlog.Load(path)
	assert.Equal(t, backlog.Queued, q.Item(1).State, "not written before the session starts: the tui doesn't wait on the backlog")
	m = deliverStart(t, m, cmd) // written alongside it
	require.Len(t, *ran, 1)
	args := strings.Join((*ran)[0], " ")
	for _, want := range []string{"agent --repo o/r", "--mux herdr", "--prompt fix the bug", "--detach"} {
		assert.Contains(t, args, want)
	}
	assert.Contains(t, m.View(), "enter attaches")
	q, _ = backlog.Load(path)
	it := q.Item(1)
	assert.Equal(t, backlog.Active, it.State)
	require.Len(t, it.Runs, 1)
	box := it.Runs[0].Box
	assert.True(t, strings.HasPrefix(box, "r-fix-bug-"), box)
	assert.Equal(t, "o/r", boxrun.ReadRegistry()[box])

	// The Board knows at once, before the next listing: a second a
	// doesn't start a second session.
	m, _ = press(t, m, "a")
	assert.True(t, m.flashErr, "a again on a task just picked up")
	m = ack(t, m)
	q, _ = backlog.Load(path)
	assert.Len(t, q.Item(1).Runs, 1)

	// Its session shows up on the next poll: one row, the task's.
	m = deliver(t, m, m.list("backlog"))
	next, _ := m.Update(tuiListMsg{resource: "runs", runs: []boxrun.Run{{Box: box, Repo: "o/r", Status: "working"}}})
	m = next.(tuiModel)
	assert.Equal(t, "g:NEEDS YOU t:3 g:READY t:2 g:WORKING t:1", keys(m.rows()))
	assert.Contains(t, m.View(), box)
}

// When onctl agent fails to start a task's session -- no box made -- the
// run is ended as failed with why, and the task is queued again: it isn't
// left under NEEDS YOU with a session that never was ("its session is
// gone"), and a picks it up again. The failure is said once, in red.
func TestTUIBoardPickUpFails(t *testing.T) {
	stubOnctl(t, "Error: HCLOUD_TOKEN is not set")
	path := stubBacklogHere(t, boardForge())
	seedBacklog(t, path)
	withCloudProvider(t, "hetzner")
	dir := t.TempDir()
	prevReg := boxrun.RegistryPath
	t.Cleanup(func() { boxrun.RegistryPath = prevReg })
	boxrun.RegistryPath = func() (string, error) { return filepath.Join(dir, "agents.json"), nil }
	m := openBoard(t)

	m.top().selected = "t:1"
	m, cmd := press(t, m, "a")
	m = deliverStart(t, m, cmd)
	q, _ := backlog.Load(path)
	it := q.Item(1)
	assert.Equal(t, backlog.Queued, it.State)
	require.Len(t, it.Runs, 1)
	assert.NotNil(t, it.Runs[0].Ended)
	assert.Equal(t, backlog.OutcomeFailed, it.Runs[0].Outcome)
	assert.Equal(t, "HCLOUD_TOKEN is not set", it.Runs[0].Error)
	assert.Contains(t, m.View(), "starting #1: HCLOUD_TOKEN is not set; it's queued again")
	m = ack(t, m)
	assert.Contains(t, keys(m.rows()), "g:QUEUED t:1")
}

// A session that opened its pull request by itself -- its box's gh not
// logged in, or the box gone since -- still gets its number on the Board:
// the Board asks GitHub for the pull request the branch heads, shows it,
// and writes it on the task with the branch, so it stays when the box goes.
func TestTUIBoardFindsPRFromBranch(t *testing.T) {
	f := boardForge()
	f.branches = map[string]int{"onctl/abc": 7}
	f.prs[7] = &forge.PR{State: "OPEN", Mergeable: "MERGEABLE", Head: "777", Base: "main", Checks: "pending"}
	path := stubBacklogHere(t, f)
	seedBacklog(t, path)
	require.NoError(t, backlog.Update(path, func(q *backlog.Backlog) error {
		it := q.Item(1)
		it.State = backlog.Active
		it.Runs = append(it.Runs, backlog.Run{Kind: backlog.Code, Box: "b1", Started: time.Now(), Launched: true})
		return nil
	}))
	m := openBoard(t)
	next, cmd := m.Update(tuiListMsg{resource: "runs", runs: []boxrun.Run{{Box: "b1", Repo: "o/r", Branch: "onctl/abc", Status: "working"}}})
	m = deliver(t, next.(tuiModel), cmd)
	m = deliver(t, m, m.listPRs())

	q, _ := backlog.Load(path)
	assert.Equal(t, 7, q.Item(1).PR, "written on the task")
	assert.Equal(t, "onctl/abc", q.Item(1).Branch)
	m = deliver(t, m, m.list("backlog"))
	var row []string
	for _, r := range m.rows() {
		if r.key == "t:1" {
			row = r.cells
		}
	}
	require.NotNil(t, row)
	assert.Equal(t, "#7", row[3], "the PR column")
	assert.Equal(t, "CI running", row[2])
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

	// The multiplexer Settings name, tmux: the session runs in it, and
	// herdr isn't asked for as well.
	require.NoError(t, saveAgentSetting("mux", "tmux"))
	line = strings.Join(sessionArgs("o/r", "r-fix-1a2b", "fix the bug"), " ")
	assert.Contains(t, line, "--mux tmux")
	assert.NotContains(t, line, "--mux herdr")
}

// A task whose session's box went away (its run still marked going, the
// box not listed for longer than a box takes to boot) waits under NEEDS
// YOU, and a starts a new session on it -- the old run ends as lost, so
// the task isn't tied to a dead box. Before, a only picked up a queued
// task: such a task could only be closed and added again.
func TestTUIBoardPickUpGoneSession(t *testing.T) {
	stubOnctl(t, "")
	path := stubBacklogHere(t, boardForge())
	require.NoError(t, backlog.Update(path, func(q *backlog.Backlog) error {
		it := q.Add("o/r", "fix the bug", "", 0, time.Now())
		it.State = backlog.Active
		it.Runs = []backlog.Run{{Kind: backlog.Code, Box: "r-dead-1", Started: time.Now().Add(-time.Hour), Launched: true}}
		return nil
	}))
	withCloudProvider(t, "hetzner")
	dir := t.TempDir()
	prevReg := boxrun.RegistryPath
	t.Cleanup(func() { boxrun.RegistryPath = prevReg })
	boxrun.RegistryPath = func() (string, error) { return filepath.Join(dir, "agents.json"), nil }
	m := openBoard(t)
	assert.Equal(t, "g:NEEDS YOU t:1", keys(m.rows()))
	assert.Equal(t, "its session is gone", m.rows()[1].cells[2])

	m.top().selected = "t:1"
	m, cmd := press(t, m, "a")
	assert.False(t, m.flashErr, "a starts a new session on it")
	require.NotNil(t, cmd, "onctl agent, in the foreground")
	m = deliver(t, m, cmd)
	q, _ := backlog.Load(path)
	it := q.Item(1)
	require.Len(t, it.Runs, 2)
	assert.Equal(t, backlog.OutcomeLost, it.Runs[0].Outcome, "the dead box's run ends")
	require.NotNil(t, it.Current())
	assert.NotEqual(t, "r-dead-1", it.Current().Box)

	// The new box isn't listed yet: it's starting, not gone, and a
	// again doesn't start a third session.
	m, _ = press(t, m, "a")
	assert.True(t, m.flashErr, "a again while its session starts")
	m = ack(t, m)
	q, _ = backlog.Load(path)
	assert.Len(t, q.Item(1).Runs, 2)
}

// A long task is cut on its row, so STATE -- why it is in its group --
// stays on a 160-column screen; enter shows the whole task.
func TestTUIBoardLongTask(t *testing.T) {
	path := stubBacklogHere(t, boardForge())
	long := strings.Repeat("after entering the settings pressing escape ", 4)
	require.NoError(t, backlog.Update(path, func(q *backlog.Backlog) error {
		q.Add("o/r", long, "", 0, time.Now())
		return nil
	}))
	m := openBoard(t)
	cell := m.rows()[1].cells[0]
	assert.LessOrEqual(t, len([]rune(cell)), boardTaskWidth+6, cell)
	assert.True(t, strings.HasSuffix(cell, "…"), cell)
	assert.Contains(t, m.View(), "queued", "STATE is on screen")
}

// Nobody is attached to a session a starts to lend it gh's login, so it
// keeps this terminal's GitHub token on its box -- ONCTL_GITHUB_TOKEN, or
// gh's -- to push and open its pull request itself. With no token here it
// still starts -- you can attach and work with it -- and says that P then
// pushes its branch and opens the pull request from here.
func TestTUIBoardPickUpGitHub(t *testing.T) {
	for _, c := range []struct{ env, gh, want string }{
		{"github_pat_x", "", "--github store"},
		{"", "gho_from_gh", "--github store"},
		{"", "", ""},
	} {
		token, want := c.env, c.want
		t.Run("env="+c.env+",gh="+c.gh, func(t *testing.T) {
			prevGH := ghAuthToken
			t.Cleanup(func() { ghAuthToken = prevGH })
			ghAuthToken = func() (string, error) {
				if c.gh == "" {
					return "", errors.New("not logged in")
				}
				return c.gh, nil
			}
			ran := stubOnctl(t, "")
			path := stubBacklogHere(t, boardForge())
			seedBacklog(t, path)
			withCloudProvider(t, "hetzner")
			dir := t.TempDir()
			prevReg := boxrun.RegistryPath
			t.Cleanup(func() { boxrun.RegistryPath = prevReg })
			boxrun.RegistryPath = func() (string, error) { return filepath.Join(dir, "agents.json"), nil }
			t.Setenv("ONCTL_GITHUB_TOKEN", token)
			m := openBoard(t)
			m.top().selected = "t:1"
			m, cmd := press(t, m, "a")
			m = deliverStart(t, m, cmd)
			require.Len(t, *ran, 1)
			args := strings.Join((*ran)[0], " ")
			if want != "" {
				assert.Contains(t, args, want)
				assert.NotContains(t, m.View(), "P opens")
				return
			}
			assert.NotContains(t, args, "--github")
			assert.Contains(t, m.View(), "so P opens its PR")
			assert.Contains(t, m.View(), "gh auth login")
		})
	}
}

// A session on Azure DevOps whose agent opened its pull request itself --
// from a branch it switched to, not onctl's -- gets its number on the
// Board too: Azure DevOps is asked for the pull request the box's branch
// heads now, by the repository's project/name in its collection, and GitHub
// isn't asked for it. o opens it on Azure DevOps.
func TestTUIBoardFindsAzureDevOpsPR(t *testing.T) {
	const repo = "https://ado.internal/DefaultCollection/proj/_git/invoice"
	stubBacklogHere(t, &mergeForge{})
	backlogForge = func(context.Context) (forge.Code, error) {
		t.Error("GitHub asked about an Azure DevOps pull request")
		return nil, errors.New("no")
	}
	f := &mergeForge{branches: map[string]int{"fix-discount-bounds": 26},
		prs: map[int]*forge.PR{26: {State: "OPEN", Mergeable: "MERGEABLE", Base: "main", Checks: "none"}}}
	var asked []string
	saved := boardAzure
	t.Cleanup(func() { boardAzure = saved })
	boardAzure = func(collection, pat string) forge.Code {
		asked = append(asked, collection+" "+pat)
		return f
	}
	t.Setenv("ONCTL_ADO_PAT", "ado-pat")

	m := openBoard(t)
	m.forge = forgeAzure
	next, cmd := m.Update(tuiListMsg{resource: "runs", runs: []boxrun.Run{{Box: "b1", Repo: repo, Branch: "fix-discount-bounds", Status: "done"}}})
	m = deliver(t, next.(tuiModel), cmd) // the sessions' arrival looks their pull requests up

	assert.Equal(t, []string{"https://ado.internal/DefaultCollection ado-pat"}, asked)
	e := m.boardEntry("s:b1")
	require.NotNil(t, e)
	assert.Equal(t, 26, e.prN)
	assert.Equal(t, repo+"/pullrequest/26", e.prURL())
	var row []string
	for _, r := range m.rows() {
		if r.key == "s:b1" {
			row = r.cells
		}
	}
	require.NotNil(t, row)
	assert.Equal(t, "#26", row[3], "the PR column")
}

// A pull request's number is read from GitHub's URLs and Azure DevOps'.
func TestPROf(t *testing.T) {
	assert.Equal(t, 12, prOf("https://github.com/o/r/pull/12"))
	assert.Equal(t, 26, prOf("https://ado.internal/DefaultCollection/proj/_git/invoice/pullrequest/26"))
	assert.Equal(t, 0, prOf("https://ado.internal/DefaultCollection/proj/_git/invoice/pullrequests"))
	assert.Equal(t, 0, prOf(""))
}
