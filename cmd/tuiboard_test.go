package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/controlplane"
	"github.com/cdalar/onctl/pkg/harness"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/cdalar/onctl/pkg/run/vm"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// useBoard points the Board at a board.json of the test's own, in a
// directory with no older backlog to copy in, and returns its path.
func useBoard(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "board.json")
	prev := boardPath
	boardPath = func() string { return path }
	t.Cleanup(func() { boardPath = prev })
	// The harnesses a new task can be given: not the network's.
	prevList := listHarnesses
	listHarnesses = func(context.Context) ([]harness.Entry, error) {
		return []harness.Entry{
			{Name: "pr-only", Description: "pull request, never merge", Source: "r/h"},
			{Name: "broken", Error: "no CLAUDE.md"},
			{Name: "pr-merge", Source: "r/h"},
		}, nil
	}
	t.Cleanup(func() { listHarnesses = prevList })
	return path
}

// seedBoard writes tasks into a board of the test's own.
func seedBoard(t *testing.T, tasks ...*board.Task) string {
	t.Helper()
	path := useBoard(t)
	require.NoError(t, board.Update(path, func(f *board.File) error { f.Tasks = tasks; return nil }))
	return path
}

func loadTasks(t *testing.T, path string) []*board.Task {
	t.Helper()
	f, err := board.Load(path)
	require.NoError(t, err)
	return f.Tasks
}

// deliver runs cmd and feeds every message it produces back to the
// model, the way Bubble Tea would.
func deliver(t *testing.T, m tuiModel, cmd tea.Cmd) tuiModel {
	t.Helper()
	for _, msg := range runCmd(cmd) {
		switch msg.(type) {
		case tuiListMsg, tuiActionMsg, tuiFlashMsg, tuiHarnessMsg:
			next, more := m.Update(msg)
			m = deliver(t, next.(tuiModel), more)
		}
	}
	return m
}

// answered is m once the box enter went to (cmd is what enter returned)
// has answered, or hasn't.
func answered(t *testing.T, m tuiModel, cmd tea.Cmd) tuiModel {
	t.Helper()
	for _, msg := range runCmd(cmd) {
		if a, ok := msg.(tuiAttachMsg); ok {
			next, _ := m.Update(a)
			return next.(tuiModel)
		}
	}
	t.Fatal("enter didn't go to a box")
	return m
}

// someRuns is a poll of the agents' boxes that finds runs: their poll is
// ssh, so the tests say what it finds.
type someRuns []boxrun.Run

func (s someRuns) List(context.Context) ([]boxrun.Run, error) { return s, nil }

// withRuns makes the poll find runs.
func withRuns(t *testing.T, runs ...boxrun.Run) {
	t.Helper()
	prev := runsSource
	runsSource = func() controlplane.Runs { return someRuns(runs) }
	prevExists := boxExists
	boxExists = func(name string) (bool, error) { return findRun(runs, name) != nil, nil }
	// No box of a test's is there to copy a conversation from.
	prevSave := saveConversationOf
	saveConversationOf = func(string) {}
	// Nor is GitHub asked about a task's pull request.
	prevPRAt := githubPRAt
	githubPRAt = func(context.Context, string, int) (taskPR, error) { return taskPR{}, nil }
	t.Cleanup(func() {
		runsSource, boxExists, saveConversationOf, githubPRAt = prev, prevExists, prevSave, prevPRAt
	})
}

// openBoard is a model on the Board, listed: the file, and the agents'
// boxes as withRuns has them (none unless it was called).
func openBoard(t *testing.T) tuiModel {
	t.Helper()
	if _, ok := runsSource().(someRuns); !ok {
		withRuns(t)
	}
	m := listed(t, tuiFixture(), 160, 40)
	return deliver(t, m, m.openView(boardView))
}

// The Board is the file: one row per task, in its order, with the
// columns straight from it. The one thing the file doesn't say is what
// the task's box says: waiting for you, or gone.
func TestTUIBoardShowsTheFile(t *testing.T) {
	withAgentConfig(t)
	t.Setenv("HOME", t.TempDir()) // no default harness: HARNESS is the pr-only a task gets
	seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "fix the bug\nwith detail", State: board.Todo},
		&board.Task{ID: 2, Repo: "o/r", Task: "bump Go", State: board.Active, Box: "r-bump", PR: "https://github.com/o/r/pull/5"},
		&board.Task{ID: 3, Repo: "o/web", Task: "docs", State: board.Active, Box: "web-docs"},
		&board.Task{ID: 4, Repo: "o/r", Task: "old", State: board.Done},
	)
	withRuns(t, boxrun.Run{Box: "r-bump", Repo: "o/r", Status: "blocked"})
	m := openBoard(t)

	assert.Equal(t, "1 2 3 4", keys(m.rows()))
	rows := m.rows()
	assert.Equal(t, []string{"1", "fix the bug", "o/r", "○ todo", "-", "-", "-", "pr-only"}, rows[0].cells, "the task's first line")
	// STATE is the task's and AGENT its agent's: an agent that waits for
	// you says nothing of whether the task is done.
	assert.Equal(t, []string{"2", "bump Go", "o/r", "◐ active", "▲ asking you", "r-bump", "#5", "pr-only"}, rows[1].cells)
	assert.Equal(t, []string{"◐ active", "✘ box gone"}, rows[2].cells[3:5])
	assert.Equal(t, []string{"✔ done", "-"}, rows[3].cells[3:5], "a done task's agent isn't the Board's business")
	assert.NotContains(t, m.View(), "NEEDS YOU", "no groups")

	m.filter.SetValue("docs")
	assert.Equal(t, "3", keys(m.rows()), "/ narrows the rows")
}

// Before the boxes are listed, a working task says only what the file
// says; once listed, an agent that starts waiting sends a desktop
// notification, and the boxes are polled from then on in any view.
func TestTUIBoardWaiting(t *testing.T) {
	seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "t", State: board.Active, Box: "r-t"})
	var mu sync.Mutex
	var notified []string
	prev := notifyDesktop
	t.Cleanup(func() { notifyDesktop = prev })
	notifyDesktop = func(title, _ string) { mu.Lock(); notified = append(notified, title); mu.Unlock() }

	withRuns(t, boxrun.Run{Box: "r-t", Status: "working"})
	m := listed(t, tuiFixture(), 160, 40)
	m.push(page{kind: pageTable, view: boardView})
	m.tasks = loadTasks(t, boardPath())
	m.loaded["board"] = true
	assert.Equal(t, []string{"◐ active", "-"}, m.rows()[0].cells[3:5], "nothing of the agent until the boxes are listed")

	m = deliver(t, m, m.openView(boardView))
	assert.Equal(t, []string{"◐ active", "● working"}, m.rows()[0].cells[3:5])
	next, _ := m.Update(tuiListMsg{resource: "runs", runs: []boxrun.Run{{Box: "r-t", Status: "blocked"}}})
	m = next.(tuiModel)
	assert.Equal(t, "▲ asking you", m.rows()[0].cells[4])
	// Its turn ending is not a question: the two are told apart, on the
	// row and in the notification.
	next, _ = m.Update(tuiListMsg{resource: "runs", runs: []boxrun.Run{{Box: "r-t", Status: "done"}}})
	m = next.(tuiModel)
	assert.Equal(t, []string{"◐ active", "▲ your turn"}, m.rows()[0].cells[3:5], "the agent's done is not the task's")
	time.Sleep(20 * time.Millisecond) // notifications go out on their own goroutine
	mu.Lock()
	assert.ElementsMatch(t, []string{"The agent asks you: r-t", "The agent's turn ended: r-t"}, notified)
	mu.Unlock()

	_ = m.openView(vmsView)
	delete(m.loading, "runs")
	m.refresh()
	assert.True(t, m.loading["runs"], "polled on every tick, whichever view shows")
}

// n asks which repo -- a list to pick from, not a filter prompt: / opens
// one, and enter in it picks at once -- then for the task, and comes back
// to the Board with it added, todo. An Azure DevOps repository takes
// tasks too.
func TestTUIBoardNew(t *testing.T) {
	path := useBoard(t)
	m := openBoard(t)
	assert.Contains(t, m.View(), "Press n to add a task")
	m.repos = []ghRepo{{FullName: "o/other"}, {FullName: "o/r"}}
	m.loaded["repos"] = true
	m.reposAt = time.Now()

	m, _ = press(t, m, "n")
	require.Equal(t, reposView, m.top().view)
	require.False(t, m.filtering, "the pick opens as a list, not in the filter")
	m, _ = press(t, m, "/")
	m = typeIn(t, m, "o/r")
	assert.Equal(t, "o/r", keys(m.rows()))
	m, _ = press(t, m, "enter")
	require.True(t, m.tasking, "enter picks at once: not one to end the filter and one to pick")
	assert.Equal(t, taskForBoard, m.taskFor)
	m = typeIn(t, m, "add a README")
	assert.Contains(t, m.View(), "New task on o/r")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	require.NotNil(t, m.dialog, "the harness is picked after the task")
	assert.Contains(t, strings.Join(m.dialog.body, "\n"), "2  pr-only - pull request, never merge")
	assert.NotContains(t, strings.Join(m.dialog.body, "\n"), "broken", "one that can't be used isn't offered")
	m, cmd = press(t, m, "1")
	m = deliver(t, m, cmd)

	assert.Equal(t, boardView, m.top().view, "back on the Board")
	assert.Len(t, m.pages, 1, "the pick is gone: esc stays on the Board, not back to it")
	assert.Empty(t, m.filter.Value(), "the pick's filter doesn't filter the Board")
	assert.Contains(t, m.flash, "added #1 on o/r")
	tasks := loadTasks(t, path)
	require.Len(t, tasks, 1)
	assert.Equal(t, board.Task{ID: 1, Repo: "o/r", Task: "add a README", State: board.Todo, Created: tasks[0].Created}, *tasks[0])
	assert.Equal(t, "1", keys(m.rows()))

	const ado = "https://ado.internal/DefaultCollection/proj/_git/web"
	next, _ := m.askBoardTask(ado)
	m = typeIn(t, next.(tuiModel), "fix the build")
	m, cmd = press(t, m, "enter")
	m = deliver(t, m, cmd)
	m, cmd = press(t, m, "1")
	m = deliver(t, m, cmd)
	assert.False(t, m.flashErr, m.flash)
	assert.Len(t, loadTasks(t, path), 2)

	// esc on the pick is back on the Board, nothing added.
	m, _ = press(t, m, "n")
	m, _ = press(t, m, "esc")
	assert.Equal(t, boardView, m.top().view)
	assert.Len(t, loadTasks(t, path), 2)
}

// The harness picked after the task's text is the task's own, which wins
// over Settings' when its agent starts; the first choice leaves it to
// Settings', and esc leaves the task unadded.
func TestTUIBoardNewPicksHarness(t *testing.T) {
	path := useBoard(t)
	withCloudProvider(t, "hetzner")
	withAgentConfig(t)
	m := openBoard(t)
	next, _ := m.askBoardTask("o/r")
	m = typeIn(t, next.(tuiModel), "tidy the docs")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	require.NotNil(t, m.dialog)
	m, cmd = press(t, m, "3") // pr-merge: 1 is Settings', 2 pr-only
	m = deliver(t, m, cmd)

	tasks := loadTasks(t, path)
	require.Len(t, tasks, 1)
	assert.Equal(t, "pr-merge", tasks[0].Harness)
	assert.Equal(t, "pr-merge", m.rows()[0].cells[7], "shown in the HARNESS column")
	assert.Contains(t, strings.Join(sessionArgs("o/r", "r-x", "tidy the docs", tasks[0].Harness), " "), "--harness pr-merge")

	next, _ = m.askBoardTask("o/r")
	m = typeIn(t, next.(tuiModel), "another")
	m, cmd = press(t, m, "enter")
	m = deliver(t, m, cmd)
	m, _ = press(t, m, "esc")
	assert.Len(t, loadTasks(t, path), 1, "esc on the pick adds nothing")

	// Nothing to pick from (the harness repository is out of reach and
	// there are none of yours): the task is added under Settings'.
	listHarnesses = func(context.Context) ([]harness.Entry, error) { return nil, errors.New("offline") }
	next, _ = m.askBoardTask("o/r")
	m = typeIn(t, next.(tuiModel), "offline task")
	m, cmd = press(t, m, "enter")
	m = deliver(t, m, cmd)
	tasks = loadTasks(t, path)
	require.Len(t, tasks, 2)
	assert.Empty(t, tasks[1].Harness)
}

// The task added is the one under the cursor, so enter starts it, as the
// flash says, and the Board scrolls to it: a new task goes at the end of
// the file, below the fold on a Board longer than the screen. And it is
// shown: a Board filtered to one state the new task isn't in shows them
// all again, rather than adding where you can't see.
func TestTUIBoardNewIsShown(t *testing.T) {
	var many []*board.Task
	for i := 1; i <= 60; i++ {
		many = append(many, &board.Task{ID: i, Repo: "o/r", Task: "older " + strconv.Itoa(i), State: board.Todo})
	}
	path := seedBoard(t, many...)
	// No harness to pick from: the task is added as it is typed.
	prevList := listHarnesses
	listHarnesses = func(context.Context) ([]harness.Entry, error) { return nil, nil }
	t.Cleanup(func() { listHarnesses = prevList })
	m := openBoard(t)
	m.repos = []ghRepo{{FullName: "o/r"}}
	m.loaded["repos"] = true
	m.reposAt = time.Now()
	require.NotContains(t, m.View(), "older 60", "a Board longer than the screen")
	require.Equal(t, "1", m.top().selected)

	m, _ = press(t, m, "n")
	m, _ = press(t, m, "enter")
	m = typeIn(t, m, "the new one")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Contains(t, m.flash, "added #61 on o/r: enter starts it")
	assert.Contains(t, m.View(), "the new one", "scrolled to it")
	assert.Equal(t, "61", m.top().selected, "the cursor is on the task added")
	assert.Len(t, loadTasks(t, path), 61)

	// Filtered to the active tasks, which a new task isn't: the filter goes.
	m, _ = press(t, m, "2")
	require.Equal(t, string(board.Active), m.boardOnly)
	m, _ = press(t, m, "n")
	m, _ = press(t, m, "enter")
	m = typeIn(t, m, "another")
	m, cmd = press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Empty(t, m.boardOnly, "a filter that would hide the task added is lifted")
	assert.Contains(t, m.View(), "another")
	assert.Equal(t, "62", m.top().selected)

	// The cards view scrolls to it too.
	m, _ = press(t, m, "v")
	require.True(t, m.boardCards)
	m, _ = press(t, m, "n")
	m, _ = press(t, m, "enter")
	m = typeIn(t, m, "a third")
	m, cmd = press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Contains(t, m.View(), "a third")
	assert.Equal(t, "63", m.top().selected)
}

// A task left empty is a session on the repo with nothing asked of the
// agent: what a on a repo was, now a row of the Board like any other, so
// no agent works where the Board doesn't show it. It starts on a new box
// with no first message.
func TestTUIBoardNewWithNoTask(t *testing.T) {
	path := useBoard(t)
	withCloudProvider(t, "boxes")
	withAgentConfig(t)
	m := openBoard(t)
	m.repos = []ghRepo{{FullName: "o/r"}}
	m.loaded["repos"] = true
	m.reposAt = time.Now()

	m, _ = press(t, m, "n")
	m, _ = press(t, m, "enter")
	require.True(t, m.tasking)
	assert.Contains(t, m.View(), "empty: a session with no task")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	m, cmd = press(t, m, "1")
	m = deliver(t, m, cmd)

	tasks := loadTasks(t, path)
	require.Len(t, tasks, 1)
	assert.Equal(t, board.Task{ID: 1, Repo: "o/r", State: board.Todo, Created: tasks[0].Created}, *tasks[0])
	assert.Equal(t, noTask, m.rows()[0].cells[1])

	line := strings.Join(sessionArgs("o/r", "r-calm-otter-1a2b", "", ""), " ")
	assert.Contains(t, line, "agent --repo o/r")
	assert.Contains(t, line, "--box r-calm-otter-1a2b")
	assert.Contains(t, line, "--detach", "the Board starts a session; enter on it attaches")
	assert.NotContains(t, line, "--prompt", "nothing to ask the agent: it waits for you")
	assert.Contains(t, strings.Join(sessionArgs("o/r", "r-fix-1a2b", "fix it", ""), " "), "--prompt fix it")
}

// e on a todo task opens the task prompt with its text, to change: what
// you typed in wrong, or want to say better, before an agent has it.
// Once the task has started its agent was given the text, so a started or
// done task keeps it -- also one started meanwhile, between the prompt
// and enter, by another onctl. A task of several lines (onctl board
// add -) is refused: the prompt is one line and would flatten it.
func TestTUIBoardEdit(t *testing.T) {
	path := seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky tset", State: board.Todo},
		&board.Task{ID: 2, Repo: "o/r", Task: "bump Go", State: board.Active, Box: "r-bump"},
		&board.Task{ID: 3, Repo: "o/r", Task: "old", State: board.Done},
		&board.Task{ID: 4, Repo: "o/r", Task: "fix the bug\nwith detail", State: board.Todo},
	)
	m := openBoard(t)

	m, _ = press(t, m, "e")
	require.True(t, m.tasking, "e on a todo task opens the prompt")
	assert.Equal(t, taskForEdit, m.taskFor)
	assert.Equal(t, "fix the flaky tset", m.task.Value(), "with the text as it is")
	assert.Contains(t, m.View(), "Edit #1")
	for range 3 {
		m, _ = press(t, m, "backspace")
	}
	m = typeIn(t, m, "est")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.False(t, m.flashErr, m.flash)
	assert.Contains(t, m.flash, "edited #1")
	assert.Equal(t, "fix the flaky test", loadTasks(t, path)[0].Task)
	assert.Equal(t, "fix the flaky test", m.rows()[0].cells[1], "the Board shows the new text")

	// esc leaves the text as it was.
	m, _ = press(t, m, "e")
	m = typeIn(t, m, " now")
	m, _ = press(t, m, "esc")
	assert.False(t, m.tasking)
	assert.Equal(t, "fix the flaky test", loadTasks(t, path)[0].Task)

	// Started between the prompt and enter: its agent has the old text.
	m, _ = press(t, m, "e")
	require.NoError(t, board.Change(path, 1, func(t *board.Task) { t.State, t.Box = board.Active, "r-fix" }))
	m = typeIn(t, m, " now")
	m, cmd = press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.True(t, m.flashErr, m.flash)
	assert.Contains(t, m.flash, "active now")
	assert.Equal(t, "fix the flaky test", loadTasks(t, path)[0].Task)
	m = ack(t, m)

	for _, c := range []struct{ id, says string }{
		{"2", "#2 is active"},
		{"3", "#3 is done"},
		{"4", "more than one line"},
	} {
		m.top().selected = c.id
		m, _ = press(t, m, "e")
		assert.False(t, m.tasking, c.id)
		assert.Contains(t, m.flash, c.says)
		m = ack(t, m)
	}
	tasks := loadTasks(t, path)
	assert.Equal(t, "bump Go", tasks[1].Task)
	assert.Equal(t, "fix the bug\nwith detail", tasks[3].Task)
}

// enter on a task with no box: a new box named for the task, written
// into the file -- working -- before it's made, and `onctl agent` on it
// with the task as the first message. When that ends with no box, the
// task is todo again, so enter tries again; a box that is there keeps the
// task working, for detaching ends `onctl agent` too.
func TestTUIBoardOpenStarts(t *testing.T) {
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky test", State: board.Todo})
	withCloudProvider(t, "boxes")
	reg := t.TempDir()
	prevReg := boxrun.RegistryPath
	t.Cleanup(func() { boxrun.RegistryPath = prevReg })
	boxrun.RegistryPath = func() (string, error) { return filepath.Join(reg, "agents.json"), nil }
	m := openBoard(t)

	m.top().selected = "1"
	m, cmd := press(t, m, "s")
	require.NotNil(t, cmd, "onctl agent, behind the screen")
	assert.Equal(t, boardView, m.top().view, "r asks nothing")
	assert.False(t, m.flashErr, m.flash)
	task := loadTasks(t, path)[0]
	assert.Equal(t, board.Active, task.State)
	assert.True(t, strings.HasPrefix(task.Box, "r-"), task.Box)
	assert.Equal(t, task.Box, m.rows()[0].cells[5], "on the row at once")
	assert.Contains(t, boxrun.ReadRegistry(), task.Box, "remembered as o/r's, so the poll finds it")

	// It never got made: todo again, and why is said.
	next, more := m.Update(tuiClaudeDoneMsg{repo: "#1", box: task.Box, item: 1, err: errors.New("exit status 1"), stderr: "Error: no quota"})
	m = deliver(t, next.(tuiModel), more)
	assert.True(t, m.flashErr)
	assert.Contains(t, m.flash, "no quota; it's todo again")
	assert.Equal(t, board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky test", State: board.Todo}, *loadTasks(t, path)[0])

	// Made, then left: working, on its box.
	m = ack(t, m)
	m, _ = press(t, m, "s")
	task = loadTasks(t, path)[0]
	withRuns(t, boxrun.Run{Box: task.Box, Repo: "o/r", Status: "working"})
	next, more = m.Update(tuiClaudeDoneMsg{repo: "#1", box: task.Box, item: 1})
	m = deliver(t, next.(tuiModel), more)
	assert.False(t, m.flashErr, m.flash)
	assert.Contains(t, m.flash, "#1's agent is working: enter goes to it")
	assert.Equal(t, board.Active, loadTasks(t, path)[0].State)
}

// enter on a task whose box is there attaches to it; one that can't be
// reached says so. A box that can't be remembered isn't started: off the
// boxes provider it would never be polled.
func TestTUIBoardOpenAttaches(t *testing.T) {
	withCloudProvider(t, "boxes")
	fakeRunBox(t)
	path := seedBoard(t,
		&board.Task{ID: 1, Repo: "acme/web", Task: "t", State: board.Active, Box: "web"},
		&board.Task{ID: 2, Repo: "acme/web", Task: "t", State: board.Active, Box: "gone"},
		&board.Task{ID: 3, Repo: "acme/web", Task: "new", State: board.Todo},
	)
	withRuns(t, boxrun.Run{Box: "web", Repo: "acme/web", Mux: "herdr"}, boxrun.Run{Box: "gone"})
	m := openBoard(t)

	m.top().selected = "1"
	_, cmd := press(t, m, "enter")
	assert.NotNil(t, cmd, "ssh to the box")
	m.top().selected = "2"
	m, cmd = press(t, m, "enter")
	m = answered(t, m, cmd)
	assert.Equal(t, "can't reach gone", m.flash)
	m = ack(t, m)

	prevReg := boxrun.RegistryPath
	t.Cleanup(func() { boxrun.RegistryPath = prevReg })
	boxrun.RegistryPath = func() (string, error) { return "", errors.New("no home") }
	m.top().selected = "3"
	m, cmd = press(t, m, "s")
	assert.True(t, m.flashErr)
	assert.Contains(t, m.flash, "remembering web-new-")
	assert.Nil(t, cmd, "no onctl agent ran")
	assert.Equal(t, board.Todo, loadTasks(t, path)[2].State)
}

// A box whose agent never started (its setup failed: an LLM it couldn't
// reach) has nothing to attach to: the row says so, and enter starts the
// agent on that same box instead of attaching to no session. Failing
// again, the task stays on its box, and enter tries again.
func TestTUIBoardOpenNotStarted(t *testing.T) {
	withCloudProvider(t, "boxes")
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "t", State: board.Active, Box: "r-t"})
	withRuns(t, boxrun.Run{Box: "r-t", Repo: "o/r", Status: boxrun.NotStarted})
	m := openBoard(t)
	assert.Equal(t, "✘ not started", m.rows()[0].cells[4])

	m.top().selected = "1"
	m, cmd := press(t, m, "enter")
	require.NotNil(t, cmd, "onctl agent on r-t, not an ssh attach (no fake box here: that would fail)")
	assert.False(t, m.flashErr, m.flash)
	assert.Equal(t, "r-t", loadTasks(t, path)[0].Box, "the same box, not a new one")

	next, more := m.Update(tuiClaudeDoneMsg{repo: "#1", box: "r-t", item: 1, err: errors.New("exit status 1"), stderr: "Error: setting Claude up for the LLM: exit status 3"})
	m = deliver(t, next.(tuiModel), more)
	assert.Contains(t, m.flash, "r-t is kept: enter tries again")
	assert.Equal(t, board.Active, loadTasks(t, path)[0].State)
}

// The pull request a task's agent opened is written into the task when
// its box reports it: the box may go, the file stays. o opens it; with
// none, o says so.
func TestTUIBoardRecordsPR(t *testing.T) {
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "t", State: board.Active, Box: "r-t"})
	m := openBoard(t)
	m.top().selected = "1"
	m, _ = press(t, m, "o")
	assert.Equal(t, "#1 has no pull request yet", m.flash)
	m = ack(t, m)

	next, more := m.Update(tuiListMsg{resource: "runs", runs: []boxrun.Run{{Box: "r-t", PR: "https://github.com/o/r/pull/9"}}})
	m = deliver(t, next.(tuiModel), more)
	assert.Equal(t, "https://github.com/o/r/pull/9", loadTasks(t, path)[0].PR)
	assert.Equal(t, "#9", m.rows()[0].cells[6])
}

// A task's row is headed by what its agent's session is about, once the
// box says so, and again when that changes: the task you typed is where
// the work started, not what it became. The task itself stays as typed:
// it is the first message of a new box.
func TestTUIBoardRecordsTitle(t *testing.T) {
	path := seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "look at the tests", State: board.Active, Box: "r-t"},
		&board.Task{ID: 2, Repo: "o/r", Task: "other", State: board.Active, Box: "r-o"})
	m := openBoard(t)
	assert.Equal(t, "look at the tests", m.rows()[0].cells[1])

	for _, title := range []string{"Fix the flaky test", "Fix the flaky test and its docs"} {
		next, more := m.Update(tuiListMsg{resource: "runs", runs: []boxrun.Run{{Box: "r-t", Title: title}, {Box: "r-o"}}})
		m = deliver(t, next.(tuiModel), more)
		assert.Equal(t, title, m.rows()[0].cells[1])
		tasks := loadTasks(t, path)
		assert.Equal(t, title, tasks[0].Title())
		assert.Equal(t, "look at the tests", tasks[0].Task)
		assert.Equal(t, "other", tasks[1].Title(), "a session with no title yet keeps the task's first line")
	}

	// A poll that finds no title (the box paused) keeps the last one.
	next, more := m.Update(tuiListMsg{resource: "runs", runs: []boxrun.Run{{Box: "r-t", Status: boxrun.Paused}}})
	m = deliver(t, next.(tuiModel), more)
	assert.Equal(t, "Fix the flaky test and its docs", loadTasks(t, path)[0].Title())
}

// ctrl-d takes a task off the Board, asked first, and deletes its box
// with it: a task deleted from the Board must not leave a box behind
// for :vms. The box goes first, so a box that couldn't be deleted keeps
// its task, to try again. A task whose box is gone already goes alone.
func TestTUIBoardDelete(t *testing.T) {
	prevDestroy := beforeDestroy
	t.Cleanup(func() { beforeDestroy = prevDestroy })
	beforeDestroy = func(string) {} // the audit and the copy of the conversation: this box isn't real
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "a", State: board.Todo},
		&board.Task{ID: 2, Repo: "o/r", Task: "b", State: board.Active, Box: "web"},
		&board.Task{ID: 3, Repo: "o/r", Task: "c", State: board.Active, Box: "r-gone"})
	m := openBoard(t)
	f := m.c.Provider().(*tuiFakeProvider)
	m.top().selected = "2"

	m, _ = press(t, m, "ctrl+d")
	require.NotNil(t, m.dialog)
	assert.Contains(t, m.View(), "deletes web, with whatever on it isn't pushed")
	m, _ = press(t, m, "esc")
	assert.Len(t, loadTasks(t, path), 3)
	assert.Empty(t, f.calls, "nothing goes until y")

	m, _ = press(t, m, "ctrl+d")
	m, cmd := press(t, m, "y")
	m = deliver(t, m, cmd)
	assert.Equal(t, []string{"destroy web"}, f.calls)
	tasks := loadTasks(t, path)
	require.Len(t, tasks, 2)
	assert.Equal(t, "1 3", keys(m.rows()))
	assert.Equal(t, "deleted #2 and web", m.flash)

	// A box the provider no longer lists: the task goes, nothing is destroyed.
	m.top().selected = "3"
	m, _ = press(t, m, "ctrl+d")
	require.NotNil(t, m.dialog)
	assert.NotContains(t, m.View(), "r-gone")
	assert.Contains(t, m.View(), "Takes it off the Board.")
	m, cmd = press(t, m, "y")
	m = deliver(t, m, cmd)
	assert.Equal(t, []string{"destroy web"}, f.calls)
	assert.Equal(t, "1", keys(m.rows()))
}

// Several tasks go at once: space selects one, ctrl-a every task listed
// -- after the state filter, so 2, ctrl-a, ctrl-d clears the active ones
// and leaves the rest -- and ctrl-d asks once about the selected tasks,
// naming them and the boxes that go, instead of the cursor's. The
// selection is read on the screen (* before the id, the count in the
// title), and esc drops it before it drops the state filter.
func TestTUIBoardDeleteSelected(t *testing.T) {
	prevDestroy := beforeDestroy
	t.Cleanup(func() { beforeDestroy = prevDestroy })
	beforeDestroy = func(string) {}
	withRuns(t, boxrun.Run{Box: "web", Repo: "o/r", Status: "working"})
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "a", State: board.Todo},
		&board.Task{ID: 2, Repo: "o/r", Task: "b", State: board.Active, Box: "web"},
		&board.Task{ID: 3, Repo: "o/r", Task: "c", State: board.Active, Box: "r-gone"},
		&board.Task{ID: 4, Repo: "o/r", Task: "d", State: board.Todo})
	m := openBoard(t)
	f := m.c.Provider().(*tuiFakeProvider)

	// space: the cursor's task, and on to the next; space again unselects.
	m, _ = press(t, m, " ")
	assert.Equal(t, map[int]bool{1: true}, m.markedTasks)
	assert.Equal(t, "2", m.currentRow().key, "space moves on")
	assert.Contains(t, m.View(), "*1 ")
	assert.Contains(t, m.View(), "1 selected")
	m, _ = press(t, m, "k")
	m, _ = press(t, m, " ")
	assert.Empty(t, m.markedTasks)

	// 2 lists the active tasks; ctrl-a selects those and no other.
	m, _ = press(t, m, "2")
	assert.Equal(t, "2 3", keys(m.rows()))
	m, _ = press(t, m, "ctrl+a")
	assert.Equal(t, map[int]bool{2: true, 3: true}, m.markedTasks)
	assert.Contains(t, m.View(), "2 selected")
	m, _ = press(t, m, "ctrl+a")
	assert.Empty(t, m.markedTasks, "ctrl-a with them all selected unselects them")
	m, _ = press(t, m, "ctrl+a")

	// esc: the selection first, the filter after.
	m, _ = press(t, m, "esc")
	assert.Empty(t, m.markedTasks)
	assert.Equal(t, string(board.Active), m.boardOnly)
	m, _ = press(t, m, "ctrl+a")
	m, _ = press(t, m, "esc")
	m, _ = press(t, m, "esc")
	assert.Equal(t, "", m.boardOnly)

	// Selected tasks the filter hides go too, wherever the cursor is.
	m, _ = press(t, m, "2")
	m, _ = press(t, m, "ctrl+a")
	m, _ = press(t, m, "1") // only the todo ones listed; #2 and #3 stay selected
	m, _ = press(t, m, "g")
	assert.Equal(t, "1", m.currentRow().key)
	m, _ = press(t, m, "ctrl+d")
	require.NotNil(t, m.dialog)
	v := m.View()
	assert.Contains(t, v, "Delete 2 tasks?")
	assert.Contains(t, v, "#2, #3")
	assert.Contains(t, v, "deletes 1 box, with whatever there isn't pushed")
	assert.Contains(t, v, "web")
	assert.NotContains(t, v, "r-gone", "a box the provider no longer lists isn't deleted")
	assert.Contains(t, v, "1 agent at work")
	m, _ = press(t, m, "n")
	assert.Len(t, loadTasks(t, path), 4)
	assert.Empty(t, f.calls, "nothing goes until y")
	assert.Equal(t, map[int]bool{2: true, 3: true}, m.markedTasks, "n keeps the selection")

	m, _ = press(t, m, "ctrl+d")
	m, cmd := press(t, m, "y")
	assert.Equal(t, "delete", m.pending["#2"])
	assert.Equal(t, "delete", m.pending["#3"])
	m = deliver(t, m, cmd)
	assert.Equal(t, []string{"destroy web"}, f.calls)
	m, _ = press(t, m, "0")
	assert.Equal(t, "1 4", keys(m.rows()))
	assert.Empty(t, m.markedTasks, "the tasks that went aren't selected any more")
	assert.NotContains(t, m.View(), "selected")

	// One task selected: asked about as the cursor's would be.
	m, _ = press(t, m, "G")
	m, _ = press(t, m, " ") // #4
	m, _ = press(t, m, "g")
	m, _ = press(t, m, "ctrl+d")
	require.NotNil(t, m.dialog)
	assert.Contains(t, m.View(), "Delete #4?")
	m, cmd = press(t, m, "y")
	m = deliver(t, m, cmd)
	assert.Equal(t, "1", keys(m.rows()))
}

// Of several tasks deleted at once, one whose box can't be deleted stays
// on the Board and stays selected: ctrl-d again tries again with just it.
func TestTUIBoardDeleteSelectedKeepsTaskWhenBoxStays(t *testing.T) {
	prevDestroy := beforeDestroy
	t.Cleanup(func() { beforeDestroy = prevDestroy })
	beforeDestroy = func(string) {}
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "a", State: board.Active, Box: "web"},
		&board.Task{ID: 2, Repo: "o/r", Task: "b", State: board.Todo})
	m := openBoard(t)
	f := m.c.Provider().(*tuiFakeProvider)
	f.destroyErr = errors.New("still booting")

	m, _ = press(t, m, "ctrl+a")
	m, _ = press(t, m, "ctrl+d")
	m, cmd := press(t, m, "y")
	m = deliver(t, m, cmd)
	assert.Equal(t, []string{"destroy web"}, f.calls)
	assert.Equal(t, "1", keys(m.rows()))
	assert.Len(t, loadTasks(t, path), 1, "the task stays with its box")
	assert.Equal(t, map[int]bool{1: true}, m.markedTasks)
	m = ack(t, m) // the popup saying why web stays
	assert.Contains(t, m.View(), "1 selected")
}

// A box that can't be deleted keeps its task: the Board says why, and
// ctrl-d again tries again.
func TestTUIBoardDeleteKeepsTaskWhenBoxStays(t *testing.T) {
	prevDestroy := beforeDestroy
	t.Cleanup(func() { beforeDestroy = prevDestroy })
	beforeDestroy = func(string) {} // the audit and the copy of the conversation: this box isn't real
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "a", State: board.Active, Box: "web"})
	m := openBoard(t)
	f := m.c.Provider().(*tuiFakeProvider)
	f.destroyErr = errors.New("still booting")
	m.top().selected = "1"

	m, _ = press(t, m, "ctrl+d")
	m, cmd := press(t, m, "y")
	m = deliver(t, m, cmd)
	assert.Equal(t, []string{"destroy web"}, f.calls)
	assert.Len(t, loadTasks(t, path), 1, "the task stays with its box")
	assert.Equal(t, "1", keys(m.rows()))
	assert.Contains(t, m.flash, "web: still booting; the task stays")
}

// Nothing on the Board: the keys that act on a row do nothing.
// A task that went wrong on one agent or model is given to another:
// ctrl-r opens a form filled in with what Settings has now, and enter puts
// the task on a new box, from the beginning, with what the form says. The
// task forgets the first attempt -- its box, pull request and title -- or
// the Board would show the old attempt's on the new one, and it keeps the
// agent and LLM as its own: continued later, it must come back to the
// agent it was started with, whatever Settings say by then.
func TestTUIBoardRestart(t *testing.T) {
	withAgentConfig(t)
	require.NoError(t, saveAgentSetting("name", agentOpenCode))
	require.NoError(t, saveAgentSetting("llmBaseURL", "http://llm:8080/v1"))
	require.NoError(t, saveAgentSetting("llmModel", "gemma"))
	path := seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky test", State: board.Active, Box: "r-old",
			PR: "https://github.com/o/r/pull/7", Session: "Flaky test"},
		&board.Task{ID: 2, Repo: "o/r", Task: "b", State: board.Todo})
	withCloudProvider(t, "boxes")
	reg := t.TempDir()
	prevReg := boxrun.RegistryPath
	t.Cleanup(func() { boxrun.RegistryPath = prevReg })
	boxrun.RegistryPath = func() (string, error) { return filepath.Join(reg, "agents.json"), nil }
	withRuns(t, boxrun.Run{Box: "r-old", Repo: "o/r", Status: "working"})
	m := openBoard(t)
	m.top().selected = "1"

	m, cmd := press(t, m, "ctrl+r")
	m = deliver(t, m, cmd)
	require.NotNil(t, m.restartForm, "a working agent's task isn't taken from it unasked")
	view := m.View()
	for _, want := range []string{"Restart #1", agentOpenCode, "http://llm:8080/v1", "gemma", "r-old is deleted"} {
		assert.Contains(t, view, want, "filled in with Settings'")
	}
	m, _ = press(t, m, "esc")
	assert.Nil(t, m.restartForm)
	assert.Equal(t, "r-old", loadTasks(t, path)[0].Box, "esc changes nothing")

	// OpenCode has no Anthropic login: the form stays, and says so.
	clear := func(m tuiModel, n int) tuiModel {
		for range n {
			m, _ = press(t, m, "backspace")
		}
		return m
	}
	m, _ = press(t, m, "ctrl+r")
	m, _ = press(t, m, "tab")
	m = clear(m, len("http://llm:8080/v1"))
	m, _ = press(t, m, "enter")
	require.NotNil(t, m.restartForm)
	assert.True(t, m.flashErr)
	assert.Contains(t, m.flash, "needs an LLM server")
	assert.Equal(t, "r-old", loadTasks(t, path)[0].Box)

	// Claude Code on Anthropic's opus, in place of Settings' local LLM.
	m, _ = press(t, m, "shift+tab")
	m, _ = press(t, m, "right") // opencode -> claude-code
	m, _ = press(t, m, "tab")
	m, _ = press(t, m, "tab")
	m = clear(m, len("gemma"))
	m, _ = press(t, m, "opus")
	m, cmd = press(t, m, "enter")
	require.NotNil(t, cmd, "onctl agent, on the new box")
	assert.Nil(t, m.restartForm)
	task := loadTasks(t, path)[0]
	assert.Equal(t, board.Active, task.State)
	assert.NotEqual(t, "r-old", task.Box)
	assert.True(t, strings.HasPrefix(task.Box, "r-"), task.Box)
	assert.Empty(t, task.PR, "the first attempt's pull request isn't the new one's")
	assert.Empty(t, task.Session)
	assert.Equal(t, "fix the flaky test", task.Task, "the same task, as the first message again")
	assert.Equal(t, []string{agentClaude, board.Anthropic, "opus"}, []string{task.Agent, task.LLM, task.Model})
	assert.Equal(t, task.Box, m.rows()[0].cells[5], "on the row at once")
	assert.Equal(t, agentOpenCode, currentAgent(), "Settings are as they were: the pick is the task's")

	// A task with no box has nothing to start again from.
	m.top().selected = "2"
	m, _ = press(t, m, "ctrl+r")
	assert.Nil(t, m.restartForm)
	require.NotNil(t, m.dialog)
	assert.True(t, m.dialog.alert, "said, not asked")
	assert.Contains(t, m.View(), "s starts it")
	assert.Equal(t, board.Todo, loadTasks(t, path)[1].State)
}

// restart on the command line takes the task off its box before it
// starts it, so the start finds a task with no box and makes a new one;
// what it was given to run on is the task's from then on.
func TestRestartingTask(t *testing.T) {
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "a", State: board.Done, Box: "r-old",
		PR: "https://github.com/o/r/pull/7", Session: "A", Harness: "pr-merge"})
	old, err := restartingTask(1, restartPick{agent: agentOpenCode, llm: " http://llm:8080/v1 ", model: "gemma"})
	require.NoError(t, err)
	assert.Equal(t, "r-old", old, "said, for its box")
	task := loadTasks(t, path)[0]
	assert.Equal(t, board.Task{ID: 1, Repo: "o/r", Task: "a", State: board.Todo, Harness: "pr-merge",
		Agent: agentOpenCode, LLM: "http://llm:8080/v1", Model: "gemma", Created: task.Created}, *task,
		"todo as when it was added, its harness kept")
	assert.Equal(t, openNewBox, howToOpen(task.Box, nil, false))

	_, err = restartingTask(1, restartPick{agent: agentOpenCode, llm: "Anthropic"})
	assert.ErrorContains(t, err, "needs an LLM server")
	_, err = restartingTask(1, restartPick{agent: "gpt"})
	assert.ErrorContains(t, err, "claude-code or opencode")
	assert.Equal(t, agentOpenCode, loadTasks(t, path)[0].Agent, "a pick that can't run changes nothing")
	_, err = restartingTask(9, restartPick{agent: agentClaude})
	assert.Error(t, err, "no such task")
	assert.Error(t, boardRestartCmd.RunE(boardRestartCmd, []string{"x"}), "not a number")
}

// Restarting a task deletes the box it was on, or each restart would leave
// a VM behind, holding its memory and disk. A pick that can't run deletes
// nothing, and a box that can't be deleted keeps its task.
func TestTUIBoardRestartDeletesBox(t *testing.T) {
	withAgentConfig(t)
	withCloudProvider(t, "boxes")
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "a", State: board.Active, Box: "web"})
	withRuns(t, boxrun.Run{Box: "web", Repo: "o/r", Status: "working"})
	f := tuiFixture()
	m := listed(t, f, 160, 40)
	m.c = box.Wrap("boxes", f) // no audit of a box that isn't there
	m = deliver(t, m, m.openView(boardView))
	m.top().selected = "1"
	restart := func(m tuiModel) (tuiModel, tuiRestartMsg) {
		m, cmd := press(t, m, "ctrl+r")
		m = deliver(t, m, cmd)
		m, cmd = press(t, m, "enter")
		assert.Equal(t, "restart", m.pending["#1"])
		got := cmd()
		if batch, ok := got.(tea.BatchMsg); ok { // with the spinner's
			got = batch[0]()
		}
		msg, ok := got.(tuiRestartMsg)
		require.True(t, ok, "%T", got)
		return m, msg
	}

	m, msg := restart(m)
	assert.Equal(t, []string{"destroy web"}, f.calls)

	failed := msg
	failed.err = errors.New("still booting")
	next, _ := m.Update(failed)
	assert.Contains(t, next.(tuiModel).View(), "still booting")
	assert.Equal(t, "web", loadTasks(t, path)[0].Box, "the task stays on its box")

	next, cmd := m.Update(msg)
	require.NotNil(t, cmd)
	assert.Equal(t, "start", next.(tuiModel).pending["#1"], "and starting")
	assert.NotEqual(t, "web", loadTasks(t, path)[0].Box, "on a new box")
}

// The command line deletes the box the same way.
func TestDeleteRestartedBox(t *testing.T) {
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "a", State: board.Active, Box: "r-old"})
	withRuns(t, boxrun.Run{Box: "r-old", Repo: "o/r"})
	var gone []string
	var fails error
	destroy := func(name string) error { gone = append(gone, name); return fails }
	p := restartPick{agent: agentClaude}

	assert.Error(t, deleteRestartedBox(1, restartPick{agent: "gpt"}, destroy))
	assert.Empty(t, gone, "a pick that can't run deletes nothing")

	require.NoError(t, deleteRestartedBox(1, p, destroy))
	assert.Equal(t, []string{"r-old"}, gone)

	fails = errors.New("still booting")
	assert.ErrorContains(t, deleteRestartedBox(1, p, destroy), "stays on it")

	withRuns(t)
	gone = nil
	require.NoError(t, deleteRestartedBox(1, p, destroy))
	assert.Empty(t, gone, "gone already")
	assert.Equal(t, "r-old", loadTasks(t, path)[0].Box, "the file is restartingTask's to change")
}

// A task's own agent and LLM come after Settings' on `onctl agent`'s
// command line, where the last one counts. Anthropic is an empty
// --llm-base-url, given: left out, Settings' server would be used.
func TestTaskArgs(t *testing.T) {
	assert.Empty(t, taskArgs(board.Task{}), "Settings' for a task with none of its own")
	assert.Equal(t, []string{"--agent=claude-code", "--llm-base-url=", "--llm-model=", "--model=opus"},
		taskArgs(board.Task{Agent: agentClaude, LLM: board.Anthropic, Model: "opus"}))
	assert.Equal(t, []string{"--agent=claude-code", "--llm-base-url=", "--llm-model="},
		taskArgs(board.Task{Agent: agentClaude, LLM: board.Anthropic}), "no --model: your Claude settings'")
	assert.Equal(t, []string{"--agent=opencode", "--llm-base-url=http://llm:8080/v1", "--llm-model=gemma"},
		taskArgs(board.Task{Agent: agentOpenCode, LLM: "http://llm:8080/v1", Model: "gemma"}))
	assert.Equal(t, "Anthropic, opus", taskLLM(board.Task{LLM: board.Anthropic, Model: "opus"}), "said when it starts: not Settings'")
	assert.Equal(t, "gemma at http://llm:8080/v1", taskLLM(board.Task{LLM: "http://llm:8080/v1", Model: "gemma"}))
	assert.Equal(t, []string{"--size", "large"}, sizeArgs("large"))
	assert.Empty(t, sizeArgs(""))
}

// board restart's flags stand in for Settings' one by one; another LLM
// doesn't inherit the model of Settings' own.
func TestRestartFlags(t *testing.T) {
	withAgentConfig(t)
	require.NoError(t, saveAgentSetting("name", agentOpenCode))
	require.NoError(t, saveAgentSetting("llmBaseURL", "http://llm:8080/v1"))
	require.NoError(t, saveAgentSetting("llmModel", "gemma"))
	withCloudProvider(t, "boxes")
	t.Setenv(envClaudeModel, "")
	set := func(args ...string) restartPick {
		t.Helper()
		c := &cobra.Command{}
		c.Flags().AddFlagSet(boardRestartCmd.LocalFlags())
		t.Cleanup(func() {
			boardAgent, boardLLM, boardModel, boardSize, boardImage = "", "", "", "", ""
			boardRestartCmd.LocalFlags().VisitAll(func(f *pflag.Flag) { f.Changed = false })
		})
		require.NoError(t, c.Flags().Parse(args))
		return restartFlags(c)
	}
	assert.Equal(t, restartPick{agent: agentOpenCode, llm: "http://llm:8080/v1", model: "gemma"}, set(), "Settings'")
	assert.Equal(t, restartPick{agent: agentClaude, llm: "anthropic", size: "large"},
		set("--agent", agentClaude, "--llm", "anthropic", "--size", "large"), "gemma is the local server's, not Anthropic's")
}

func TestTUIBoardEmptyKeys(t *testing.T) {
	useBoard(t)
	m := openBoard(t)
	for _, k := range []string{"enter", "o", "ctrl+d"} {
		mm, cmd := press(t, m, k)
		assert.Nil(t, cmd, k)
		assert.Empty(t, mm.flash, k)
	}
}

// The first time, with no board.json, the open tasks of the older
// backlog files -- this machine's and each project's -- are copied in, so
// none are lost: a running one keeps its box, a pull request becomes its
// URL. Done and cancelled ones aren't work any more. It happens once:
// a task deleted from the Board doesn't come back.
func TestBoardImportsBacklogs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "board.json")
	prev := boardPath
	boardPath = func() string { return path }
	t.Cleanup(func() { boardPath = prev })
	created := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	write := func(p string, v any) {
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		b, err := json.Marshal(v)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(p, b, 0o600))
	}
	type item = map[string]any
	write(filepath.Join(dir, "backlog.json"), item{"next": 4, "items": []item{
		{"id": 1, "repo": "o/r", "goal": "queued one", "state": "queued", "created": created},
		{"id": 2, "repo": "o/r", "goal": "running one", "state": "active", "pr": 5, "created": created,
			"runs": []item{{"box": "old-box", "ended": created}, {"box": "r-run"}}},
		{"id": 3, "repo": "o/r", "goal": "merged", "state": "done"},
	}})
	write(filepath.Join(dir, "projects", "o", "shop-project", "backlog.json"), item{"items": []item{
		{"id": 1, "repo": "https://ado.internal/c/p/_git/web", "goal": "ado one", "state": "needs_you", "pr": 7},
		{"id": 2, "repo": "o/x", "goal": "called off", "state": "cancelled"},
	}})

	f, err := loadBoard()
	require.NoError(t, err)
	require.Len(t, f.Tasks, 3)
	assert.Equal(t, board.Task{ID: 1, Repo: "o/r", Task: "queued one", State: board.Todo, Created: created}, *f.Tasks[0])
	assert.Equal(t, board.Task{ID: 2, Repo: "o/r", Task: "running one", State: board.Active, Box: "r-run", PR: "https://github.com/o/r/pull/5", Created: created}, *f.Tasks[1])
	assert.Equal(t, 3, f.Tasks[2].ID, "numbered anew: two files may share numbers")
	assert.Equal(t, board.Todo, f.Tasks[2].State)
	assert.Equal(t, "https://ado.internal/c/p/_git/web/pullrequest/7", f.Tasks[2].PR)

	require.NoError(t, board.Update(path, func(f *board.File) error { f.Tasks = nil; return nil }))
	f, err = loadBoard()
	require.NoError(t, err)
	assert.Empty(t, f.Tasks, "copied once")
}

// onctl board: add from the command line, list, done.
func TestBoardCommands(t *testing.T) {
	path := useBoard(t)
	boardRepo, boardHarness = "o/r", "merge"
	t.Cleanup(func() { boardRepo, boardHarness = "", "" })
	out := captureStdout(t, func() { require.NoError(t, boardAddCmd.RunE(boardAddCmd, []string{"fix", "the", "test"})) })
	assert.Contains(t, out, "Added #1 on o/r. onctl board start 1 starts it.")
	out = captureStdout(t, func() { require.NoError(t, boardDoneCmd.RunE(boardDoneCmd, []string{"#1"})) })
	assert.Contains(t, out, "#1 is done.")
	assert.Equal(t, board.Done, loadTasks(t, path)[0].State)

	out = captureStdout(t, func() { require.NoError(t, boardList()) })
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, 2)
	assert.Equal(t, []string{"ID", "TASK", "REPO", "STATE", "BOX", "PR", "HARNESS"}, strings.Fields(lines[0]))
	assert.Equal(t, []string{"1", "fix", "the", "test", "o/r", "done", "-", "-", "merge"}, strings.Fields(lines[1]), "--harness is the task's own rules")

	assert.Error(t, boardDoneCmd.RunE(boardDoneCmd, []string{"9"}), "no such task")
	assert.Error(t, boardDoneCmd.RunE(boardDoneCmd, []string{"x"}), "not a number")
	assert.Error(t, boardAddCmd.RunE(boardAddCmd, []string{" "}), "an empty task")
}

func TestSessionArgs(t *testing.T) {
	withAgentConfig(t)
	t.Setenv(envTUIAgent, agentOpenCode)
	args := sessionArgs("o/r", "r-fix-1a2b", "fix the bug", "", "--pr", "7")
	line := strings.Join(args, " ")
	assert.Contains(t, args, "--detach", "starting is one action, attaching another: enter on the session")
	assert.NotContains(t, args, "-p")
	assert.Contains(t, line, "agent --repo o/r --pr 7")
	assert.Contains(t, line, "--box r-fix-1a2b --detach --mux herdr --prompt fix the bug"+boxrun.PRInstruction)
	assert.Contains(t, line, "--agent opencode")

	// The multiplexer Settings name, tmux: the session runs in it, and
	// herdr isn't asked for as well.
	require.NoError(t, saveAgentSetting("mux", "tmux"))
	line = strings.Join(sessionArgs("o/r", "r-fix-1a2b", "fix the bug", ""), " ")
	assert.Contains(t, line, "--mux tmux")
	assert.NotContains(t, line, "--mux herdr")
}

// A task's agent works unwatched with permissions off and your GitHub
// token, so nothing but your own choice of rules takes "pull request,
// never merge" away from it.
func TestSessionArgsGiveATaskPROnly(t *testing.T) {
	withAgentConfig(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	rules := ""
	harnessOf := func(first string) string {
		args := sessionArgs("o/r", "r-fix-1a2b", first, rules)
		got := ""
		for i, a := range args {
			if a == "--harness" {
				require.Empty(t, got, "one --harness: the last would win, whoever's it is")
				got = args[i+1]
			}
		}
		return got
	}
	assert.Equal(t, harness.PROnly, harnessOf("fix the bug"))
	assert.Empty(t, harnessOf(""), "a session with no task is yours to drive: no rules unasked")

	require.NoError(t, os.MkdirAll(filepath.Join(home, boxrun.CLI.Dir, "harness", "default"), 0o755))
	assert.Empty(t, harnessOf("fix the bug"), "your default harness is what the run picks itself")

	require.NoError(t, saveAgentSetting("harness", harness.None))
	assert.Equal(t, harness.None, harnessOf("fix the bug"), "none in Settings is a choice too")

	// The task's own rules are for this task: they win over Settings',
	// so one task can be let to merge while the others can't.
	rules = "merge"
	assert.Equal(t, "merge", harnessOf("fix the bug"))
	assert.Equal(t, "merge", harnessOf(""))
}

// The HARNESS column says which harness a task's agent works under, not
// only the one you picked for the task: a task left to Settings or to
// pr-only used to show "-", as if its agent had no rules. The column is
// what sessionArgs gives the run, with "default" where the run picks up
// your default harness unasked.
func TestBoardHarnessColumnIsWhatTheRunGets(t *testing.T) {
	withAgentConfig(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	runGets := func(first, rules string) string {
		args := sessionArgs("o/r", "r-fix-1a2b", first, rules)
		if i := slices.Index(args, "--harness"); i >= 0 {
			return args[i+1]
		}
		if hasDefaultHarness() {
			return "default"
		}
		return ""
	}
	check := func(why string) {
		t.Helper()
		for _, task := range []board.Task{
			{Task: "fix the bug"},
			{Task: "fix the bug", Harness: "merge"},
			{Task: ""}, // a session with nothing asked of the agent yet
		} {
			assert.Equal(t, runGets(task.Task, task.Harness), taskHarness(&task, unaskedHarness()), "%s: task %q, own harness %q", why, task.Task, task.Harness)
		}
	}
	assert.Equal(t, harness.PROnly, taskHarness(&board.Task{Task: "fix the bug"}, unaskedHarness()))
	check("nothing chosen: pr-only for a task, none for an empty session")

	require.NoError(t, os.MkdirAll(filepath.Join(home, boxrun.CLI.Dir, "harness", "default"), 0o755))
	check("your default harness")

	require.NoError(t, saveAgentSetting("harness", harness.None))
	check("none in Settings")
	require.NoError(t, saveAgentSetting("harness", "pr-merge"))
	check("a harness in Settings")
}

// The HARNESS column is on the screen only while it tells the tasks
// apart: every task on a Board left to pr-only works under the same
// harness, and a column of "pr-only" says nothing worth the room. The
// row keeps its cell, so the column is back the moment one task's
// harness differs from the others' shown.
func TestBoardHarnessColumnOnlyWhenTasksDiffer(t *testing.T) {
	withAgentConfig(t)
	t.Setenv("HOME", t.TempDir())
	seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "fix the bug", State: board.Todo},
		&board.Task{ID: 2, Repo: "o/r", Task: "bump Go", State: board.Active, Box: "r-bump", PR: "https://github.com/o/r/pull/5"},
	)
	withRuns(t)
	m := openBoard(t)
	v := m.View()
	assert.NotContains(t, v, "HARNESS", "every task works under pr-only: the column says nothing")
	assert.NotContains(t, v, "pr-only")
	assert.Contains(t, v, "#5", "the columns before it stay")
	assert.Equal(t, "pr-only", m.rows()[0].cells[7], "the row keeps what the agent works under")

	m.tasks[0].Harness = "pr-merge"
	v = m.View()
	assert.Contains(t, v, "HARNESS", "one task's harness differs: the column tells them apart")
	assert.Contains(t, v, "pr-merge")
	assert.Contains(t, v, "pr-only")

	m.filter.SetValue("bump")
	assert.NotContains(t, m.View(), "HARNESS", "the rows shown are what counts: one task is under one harness")
}

// h on a todo task opens the harness pick, whose other… row takes rules
// typed in, and writes them into the file: it starts under them. (A task
// that has started: conversation_test.go.)
func TestBoardRulesKey(t *testing.T) {
	withHarnessRepo(t)
	path := seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky test", State: board.Todo},
		&board.Task{ID: 2, Repo: "o/r", Task: "bump Go", State: board.Active, Box: "r-bump"},
	)
	withRuns(t)
	m := openBoard(t)
	m, cmd := press(t, m, "h")
	require.Equal(t, harnessPickView, m.top().view)
	m = deliver(t, m, cmd)
	m.top().selected = harnessPickOther
	m, _ = press(t, m, "enter")
	require.True(t, m.tasking)
	for _, r := range "merge" {
		m, _ = press(t, m, string(r))
	}
	m, cmd = press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Equal(t, boardView, m.top().view, "typed: back on the Board")
	assert.Equal(t, "merge", loadTasks(t, path)[0].Harness)
	assert.Equal(t, "merge", m.rows()[0].cells[7], "the Board says which harness a task has")
}

// A pull request's number is read from GitHub's URLs and Azure DevOps'.
func TestPROf(t *testing.T) {
	assert.Equal(t, 12, prOf("https://github.com/o/r/pull/12"))
	assert.Equal(t, 26, prOf("https://ado.internal/DefaultCollection/proj/_git/invoice/pullrequest/26"))
	assert.Equal(t, 0, prOf("https://ado.internal/DefaultCollection/proj/_git/invoice/pullrequests"))
	assert.Equal(t, 0, prOf(""))
	assert.Equal(t, "#12", prLabel("https://github.com/o/r/pull/12"))
}

// Opening a task never leaves its session behind for a new box while its
// box is there, whatever state it's in: a new one would start the task over
// and strand the conversation.
func TestHowToOpen(t *testing.T) {
	for _, tc := range []struct {
		name   string
		box    string
		run    *boxrun.Run
		exists bool
		want   taskOpening
	}{
		{"no box yet", "", nil, false, openNewBox},
		{"box gone", "b", nil, false, openNewBox},
		{"there, but not answering", "b", nil, true, openContinue},
		{"paused", "b", &boxrun.Run{Status: boxrun.Paused}, true, openContinue},
		{"dead since the host rebooted", "b", &boxrun.Run{Status: boxrun.Dead}, true, openContinue},
		{"agent stopped", "b", &boxrun.Run{Status: boxrun.Stopped}, true, openContinue},
		{"agent never started", "b", &boxrun.Run{Status: boxrun.NotStarted}, true, openStart},
		{"working", "b", &boxrun.Run{Status: "working"}, true, openAttach},
		{"done", "b", &boxrun.Run{Status: "done"}, true, openAttach},
	} {
		assert.Equal(t, tc.want, howToOpen(tc.box, tc.run, tc.exists), tc.name)
	}
}

// Continuing doesn't send the task again: the agent would start it over.
func TestContinueArgs(t *testing.T) {
	line := strings.Join(continueArgs("o/r", "r-fix-1a2b", ""), " ")
	assert.Contains(t, line, "--repo o/r")
	assert.Contains(t, line, "--box r-fix-1a2b")
	assert.Contains(t, line, "--continue")
	assert.NotContains(t, line, "--prompt")
	assert.NotContains(t, line, "--mux", "the box knows its own; another is refused while a session runs in it")
}

// A continued session has its harness put on the box again, so the task's
// own must go with it, or Settings' takes its place: a pr-merge task would
// stop merging once continued.
func TestContinueArgsKeepsTheTasksHarness(t *testing.T) {
	withAgentConfig(t)
	require.NoError(t, saveAgentSetting("harness", "pr-only"))
	args := continueArgs("o/r", "r-fix-1a2b", "pr-merge")
	assert.Contains(t, strings.Join(args, " "), "--harness pr-merge")
	assert.NotContains(t, args, "pr-only")
	assert.Contains(t, strings.Join(continueArgs("o/r", "r-fix-1a2b", ""), " "), "--harness pr-only")
}

// A paused task says so, and enter keeps it on its box. A continue that
// fails leaves the task on that box too, even while the box isn't listed
// among the sessions: putting it back to todo would lose the session.
func TestTUIBoardOpenPaused(t *testing.T) {
	withCloudProvider(t, "boxes")
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "t", State: board.Active, Box: "r-t"})
	withRuns(t, boxrun.Run{Box: "r-t", Repo: "o/r", Status: boxrun.Paused})
	m := openBoard(t)
	assert.Equal(t, "‖ paused", m.rows()[0].cells[4])
	m.top().selected = "1"
	m, cmd := press(t, m, "enter")
	require.NotNil(t, cmd)
	assert.False(t, m.flashErr, m.flash)
	assert.Equal(t, "r-t", loadTasks(t, path)[0].Box)
	assert.Equal(t, "start", m.pending["#1"], "resumed behind the screen: a box that doesn't answer would keep the terminal until ssh gives up")

	withRuns(t) // not answering any more
	boxExists = func(string) (bool, error) { return true, nil }
	next, more := m.Update(tuiClaudeDoneMsg{repo: "#1", box: "r-t", item: 1, err: errors.New("exit status 1"), stderr: "Error: no ssh"})
	_ = deliver(t, next.(tuiModel), more)
	assert.Equal(t, board.Active, loadTasks(t, path)[0].State)
	assert.Equal(t, "r-t", loadTasks(t, path)[0].Box)
}

// Going to a task's agent is ssh to its box, and a box that doesn't answer
// keeps ssh waiting. Enter mustn't do that between two keys: the tui
// would take no key and draw nothing until ssh gave up.
func TestTUIBoardEnterReachesTheBoxBehindTheScreen(t *testing.T) {
	withCloudProvider(t, "boxes")
	seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "t", State: board.Active, Box: "r-t"},
		&board.Task{ID: 2, Repo: "o/r", Task: "u", State: board.Active, Box: "r-u"})
	withRuns(t, boxrun.Run{Box: "r-t", Repo: "o/r", Status: "working"}, boxrun.Run{Box: "r-u", Repo: "o/r", Status: "working"})
	reached := 0
	prev := agentConn
	t.Cleanup(func() { agentConn = prev })
	agentConn = func(context.Context, string) *boxSSH { reached++; return nil } // it doesn't answer
	m := openBoard(t)

	m.top().selected = "1"
	m, cmd := press(t, m, "enter")
	assert.Zero(t, reached, "the box is reached by the command enter returns, not by enter")
	assert.Equal(t, "r-t", m.attaching)

	// Enter on another task meanwhile waits for the first: two would
	// each take the terminal when their box answers.
	m.top().selected = "2"
	m, second := press(t, m, "enter")
	assert.Empty(t, runCmd(second))
	assert.Equal(t, "r-t", m.attaching)
	assert.Contains(t, m.flash, "r-t")

	m = answered(t, m, cmd)
	assert.Equal(t, 1, reached)
	assert.Empty(t, m.attaching, "the next enter tries again")
	assert.True(t, m.flashErr)
	assert.Contains(t, m.flash, "can't reach r-t")
}

// pollsFail is a poll of the agents' boxes that mustn't happen.
type pollsFail struct{ t *testing.T }

func (p pollsFail) List(context.Context) ([]boxrun.Run, error) {
	p.t.Error("the agents' boxes were polled")
	return nil, nil
}

// `onctl agent` returning doesn't poll the boxes to see whether the
// task's is there: the Board polls them at that moment too, and two ssh
// opening a box's shared connection at once has the loser complain on the
// tui's screen ("ControlSocket ... already exists").
func TestTaskStartEndedDoesNotPollTheBoxes(t *testing.T) {
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "t", State: board.Active, Box: "r-t"})
	withRuns(t)
	runsSource = func() controlplane.Runs { return pollsFail{t} }

	boxExists = func(string) (bool, error) { return true, nil }
	reverted, err := taskStartEnded(1, "r-t")
	require.NoError(t, err)
	assert.False(t, reverted)
	assert.Equal(t, board.Active, loadTasks(t, path)[0].State)

	boxExists = func(string) (bool, error) { return false, nil }
	reverted, err = taskStartEnded(1, "r-t")
	require.NoError(t, err)
	assert.True(t, reverted)
	assert.Equal(t, board.Todo, loadTasks(t, path)[0].State)
}

// --continue is about a box that's there: it needs to be told which, and
// takes nothing that starts something new.
func TestCheckContinue(t *testing.T) {
	defer func(c bool, b, p string) { claudeContinue, claudeBox, claudePrompt = c, b, p }(claudeContinue, claudeBox, claudePrompt)
	claudeContinue, claudeBox, claudePrompt = true, "", ""
	assert.ErrorContains(t, checkContinue(), "--box")
	claudeBox = "r-t"
	assert.NoError(t, checkContinue())
	claudePrompt = "do it again"
	assert.ErrorContains(t, checkContinue(), "--prompt")
}

// Starting and attaching are two actions: what `onctl board start` and
// `open` do with a task depends only on what is on its box. A todo task
// gets a new box; one whose agent is working is attached to, and start
// leaves it alone.
func TestBoardOpening(t *testing.T) {
	useBoard(t)
	todo, err := addBoardTask("o/r", "fix the flaky test", "")
	require.NoError(t, err)
	withRuns(t)
	_, r, how, _, err := boardOpening(strconv.Itoa(todo.ID))
	require.NoError(t, err)
	assert.Nil(t, r)
	assert.Equal(t, openNewBox, how)

	require.NoError(t, startingTask(todo.ID, "", "r-fix-1a2b"))
	withRuns(t, boxrun.Run{Box: "r-fix-1a2b", Repo: "o/r", Status: "working"})
	task, r, how, _, err := boardOpening(strconv.Itoa(todo.ID))
	require.NoError(t, err)
	assert.Equal(t, "r-fix-1a2b", task.Box)
	require.NotNil(t, r)
	assert.Equal(t, openAttach, how)

	_, _, _, _, err = boardOpening("99")
	assert.Error(t, err)
}

// enter on a task with no box asks which image its box is made from, so
// one session can run on another image than Settings' default: the pick
// has the default first, so enter again starts it as r does, and a row's
// image goes to that session alone -- Settings keep theirs.
func TestTUIBoardOpenAsksTheImage(t *testing.T) {
	withAgentConfig(t)
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky test", State: board.Todo})
	withCloudProvider(t, "boxes") // the fixture's: it lists images
	reg := t.TempDir()
	prevReg := boxrun.RegistryPath
	t.Cleanup(func() { boxrun.RegistryPath = prevReg })
	boxrun.RegistryPath = func() (string, error) { return filepath.Join(reg, "agents.json"), nil }
	require.NoError(t, saveAgentSetting(agentImageKey("boxes"), "debian-12"))
	m := openBoard(t)

	m.top().selected = "1"
	m, cmd := press(t, m, "enter")
	require.Equal(t, imagePickView, m.top().view)
	m = deliver(t, m, cmd)
	assert.Equal(t, board.Todo, loadTasks(t, path)[0].State, "nothing started yet")
	assert.Equal(t, []string{"default", "debian-12", "*"}, m.rows()[0].cells, "Settings' image is the default")
	assert.Equal(t, imagePickDefault, m.currentRow().key, "enter again takes the default")

	m.top().selected = "ubuntu-24.04"
	m, cmd = press(t, m, "enter")
	require.NotNil(t, cmd, "onctl agent, behind the screen")
	assert.Equal(t, boardView, m.top().view)
	assert.Equal(t, board.Active, loadTasks(t, path)[0].State)
	assert.Equal(t, "debian-12", agentFileSettings()["boxesImage"], "the default stays")

	assert.Equal(t, []string{"--image", "ubuntu-24.04"}, imageArgs("ubuntu-24.04"))
	assert.Empty(t, imageArgs(""), "the default: onctl agent takes Settings'")
	assert.Contains(t, strings.Join(sessionArgs("o/r", "r-t", "t", "", imageArgs("ubuntu-24.04")...), " "), "--image ubuntu-24.04")

	// A provider that can't list its images: enter starts it, as before.
	seedBoard(t, &board.Task{ID: 2, Repo: "o/r", Task: "t", State: board.Todo})
	withCloudProvider(t, "ch")
	m = openBoard(t)
	m.top().selected = "2"
	m, cmd = press(t, m, "enter")
	require.NotNil(t, cmd)
	assert.Equal(t, boardView, m.top().view)
}

// r on a task whose agent is running starts nothing, and doesn't go to
// it: that is enter's.
func TestTUIBoardStartKeyLeavesARunningAgent(t *testing.T) {
	withCloudProvider(t, "boxes")
	seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "t", State: board.Active, Box: "r-t"})
	withRuns(t, boxrun.Run{Box: "r-t", Repo: "o/r", Status: "working"})
	m := openBoard(t)
	m.top().selected = "1"
	m, _ = press(t, m, "s")
	assert.Contains(t, m.flash, "running already")
	assert.Equal(t, boardView, m.top().view)
}

// A task whose box was deleted still has the box's name in the file, and
// enter on it starts a new one. Where the provider lists its images that
// goes through the image pick, which must start it: refusing it for the
// name of a box that is gone leaves the task with no way to start again.
func TestTUIBoardOpenAfterItsBoxIsDeleted(t *testing.T) {
	withAgentConfig(t)
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky test", State: board.Active, Box: "r-gone-1234"})
	withCloudProvider(t, "boxes") // the fixture's: it lists images
	reg := t.TempDir()
	prevReg := boxrun.RegistryPath
	t.Cleanup(func() { boxrun.RegistryPath = prevReg })
	boxrun.RegistryPath = func() (string, error) { return filepath.Join(reg, "agents.json"), nil }
	m := openBoard(t) // no runs, and no such VM: the box is gone

	m.top().selected = "1"
	m, cmd := press(t, m, "enter")
	require.Equal(t, imagePickView, m.top().view)
	m = deliver(t, m, cmd)

	m, cmd = press(t, m, "enter") // the default image
	require.Nil(t, m.dialog, "no error: the box it had is gone")
	require.NotNil(t, cmd, "onctl agent, behind the screen")
	assert.Equal(t, boardView, m.top().view)
	got := loadTasks(t, path)[0]
	assert.Equal(t, board.Active, got.State)
	assert.NotEqual(t, "r-gone-1234", got.Box, "a new box, not the deleted one's name")
	assert.NotEmpty(t, got.Box)
}

// The number keys list only the tasks in one state, so a long Board is
// read a state at a time: 1 todo, 2 doing, 3 done -- the file's states, in
// the order a task goes through them -- and 4 the tasks whose agent waits
// for you, which no state of the file says. The title says which, the
// same key again, 0 or esc lists them all, and / narrows what is listed.
// It holds in the cards too.
func TestTUIBoardNumberKeysFilterByState(t *testing.T) {
	seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "fix the bug", State: board.Todo},
		&board.Task{ID: 2, Repo: "o/r", Task: "bump Go", State: board.Active, Box: "r-bump"},
		&board.Task{ID: 3, Repo: "o/web", Task: "docs", State: board.Active, Box: "web-docs"},
		&board.Task{ID: 4, Repo: "o/r", Task: "old", State: board.Done},
		&board.Task{ID: 5, Repo: "o/web", Task: "fix the docs build", State: board.Todo},
	)
	withRuns(t,
		boxrun.Run{Box: "r-bump", Repo: "o/r", Status: "blocked"},
		boxrun.Run{Box: "web-docs", Repo: "o/web", Status: "working"},
	)
	m := openBoard(t)
	for _, k := range [][2]string{{"1", "1 5"}, {"2", "2 3"}, {"3", "4"}, {"4", "2"}, {"0", "1 2 3 4 5"}} {
		m, _ = press(t, m, k[0])
		assert.Equal(t, k[1], keys(m.rows()), k[0])
	}

	m, _ = press(t, m, "2")
	assert.Contains(t, m.View(), "Board<active>[2]", "the title says what is listed")
	m, _ = press(t, m, "v")
	assert.Contains(t, m.View(), "Board<active>[2]", "in the cards too")
	assert.NotContains(t, m.View(), "fix the bug")
	m, _ = press(t, m, "v")
	m, _ = press(t, m, "2")
	assert.Equal(t, "1 2 3 4 5", keys(m.rows()), "the same key again lists them all")

	m, _ = press(t, m, "1")
	m.filter.SetValue("docs")
	assert.Equal(t, "5", keys(m.rows()), "/ narrows the state's tasks")
	m, _ = press(t, m, "esc")
	assert.Equal(t, "1 5", keys(m.rows()), "esc clears the / filter first")
	m, _ = press(t, m, "esc")
	assert.Equal(t, "1 2 3 4 5", keys(m.rows()), "then the state")
	assert.Equal(t, boardView, m.top().view)

	m, _ = press(t, m, "4")
	m, _ = press(t, m, "ctrl+d")
	if assert.NotNil(t, m.dialog) {
		assert.Equal(t, "Delete #2?", m.dialog.title, "a key acts on the task shown, not the row it would be unfiltered")
	}
	m, _ = press(t, m, "esc")

	// An empty state says so, and how to get the rest back; an empty
	// Board still says how to add a task.
	seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "fix the bug", State: board.Todo})
	m = openBoard(t)
	m, _ = press(t, m, "3")
	assert.Contains(t, m.View(), "No done tasks. 0 shows them all.")
}

// The Board is seen before it is read: each task's state and its agent's
// have a mark and a colour of their own, in the rows and on the cards, so
// the tasks that wait for you stand out from those at work and those
// done. The title tallies them by the same marks, whatever a filter
// hides. A done task is greyed but for its mark; a card's border is its
// agent's colour.
func TestTUIBoardMarksAndColours(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.ANSI256) // a test has no terminal: no colours to look at otherwise
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })
	seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "fix the bug", State: board.Todo},
		&board.Task{ID: 2, Repo: "o/r", Task: "bump Go", State: board.Active, Box: "r-bump", PR: "https://github.com/o/r/pull/5"},
		&board.Task{ID: 3, Repo: "o/web", Task: "docs", State: board.Active, Box: "web-docs"},
		&board.Task{ID: 4, Repo: "o/r", Task: "old", State: board.Done},
	)
	withRuns(t,
		boxrun.Run{Box: "r-bump", Repo: "o/r", Status: "blocked"},
		boxrun.Run{Box: "web-docs", Repo: "o/web", Status: "working"},
	)
	m := openBoard(t)
	// The cursor is on #1: the selected row is drawn in one colour, and none of #1 is looked at.

	waiting, working := k9s.state["blocked"], k9s.state["running"]
	assert.NotEqual(t, waiting.GetForeground(), working.GetForeground(), "waiting for you doesn't look like at work")
	// in is text as style starts it: a cell is padded before it is coloured.
	in := func(style lipgloss.Style, text string) string {
		return strings.SplitN(style.Render("\x00"), "\x00", 2)[0] + text
	}
	for _, layout := range []string{"rows", "cards"} {
		v := m.View()
		assert.Contains(t, v, k9s.state["todo"].Render("○ 1")+" "+k9s.state["active"].Render("◐ 2")+" "+
			k9s.state["done"].Render("✔ 1")+" "+waiting.Render("▲ 1"), "%s: the title's tally", layout)
		assert.Contains(t, v, in(waiting, "▲ asking you"), layout)
		assert.Contains(t, v, in(working, "● working"), layout)
		assert.Contains(t, v, in(k9s.state["pr"], "#5"), layout)
		assert.Contains(t, v, in(k9s.state["done"], "✔ done"), "%s: done keeps its mark's colour", layout)
		assert.Contains(t, v, in(k9s.dim, "old"), "%s: the rest of a done task is grey", layout)
		m, _ = press(t, m, "v")
	}

	// A filter hides rows, not what the tally counts.
	m, _ = press(t, m, "1")
	assert.Contains(t, m.View(), waiting.Render("▲ 1"))
	m, _ = press(t, m, "0")

	// On the cards the border says it too.
	assert.Contains(t, m.taskCard(m.boardTask("2"), false)[0], in(waiting.UnsetBold(), "╭"), "a waiting card's border is the waiting colour")
	assert.Contains(t, m.taskCard(m.boardTask("3"), false)[0], in(working, "╭"))
	assert.Contains(t, m.taskCard(m.boardTask("4"), false)[0], in(k9s.dim, "╭"))
	assert.Contains(t, m.taskCard(m.boardTask("2"), true)[0], in(selectedBorder, "╭"), "the selected card's is the selection's")
}

// r starts a task's agent and leaves it, so there is nothing for the
// terminal to show but progress: the tui stays on the screen, "starting
// #N" turns in the header, each line of the start's progress shows on the
// crumbs line as it comes, and the end of the start takes it all down.
// (Attaching to an agent is different: that needs the terminal.)
func TestTUIBoardStartKeyStaysOnScreen(t *testing.T) {
	seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky test", State: board.Todo})
	withCloudProvider(t, "boxes")
	reg := t.TempDir()
	prevReg := boxrun.RegistryPath
	t.Cleanup(func() { boxrun.RegistryPath = prevReg })
	boxrun.RegistryPath = func() (string, error) { return filepath.Join(reg, "agents.json"), nil }
	m := openBoard(t)

	m.top().selected = "1"
	m, cmd := press(t, m, "s")
	require.NotNil(t, cmd)
	assert.Equal(t, "start", m.pending["#1"], "the header's spinner is for it")
	assert.Contains(t, m.View(), "starting #1")
	assert.Equal(t, "starting #1...", m.flash)
	assert.False(t, m.flashErr)
	assert.Equal(t, "◌ starting", m.rows()[0].cells[4], "and the task's own row says so, before any progress")

	next, more := m.Update(tuiChildLineMsg{name: "#1", line: "Creating r-fix-1a2b on hetzner (debian-12, cx22)...", next: func() tea.Msg { return nil }})
	m = next.(tuiModel)
	require.NotNil(t, more, "the next line is read")
	assert.Equal(t, "#1: Creating r-fix-1a2b on hetzner (debian-12, cx22)...", m.flash)
	assert.Equal(t, "start", m.pending["#1"], "still starting")
	// The crumbs line is one line for the whole screen, and the next
	// thing said takes it: the row and the card of the task keep how far
	// its start has got, cut to what a row has room for.
	assert.Equal(t, "◌ starting · Creating r-fix-1a2b on hetzner (debian-…", m.rows()[0].cells[4])
	m, _ = press(t, m, "v")
	assert.Contains(t, m.View(), "◌ starting")
	assert.Contains(t, m.View(), "Creating r-fix-1a2b", "the card has it too")
	m, _ = press(t, m, "v")

	// enter while it starts would run a second, attached start against
	// the half-made box and take the terminal until it answers: the keys
	// that act on the task wait for the start to end.
	for _, key := range []string{"enter", "r", "ctrl+r", "h", "ctrl+d"} {
		m, _ = press(t, m, key)
		assert.Equal(t, "#1 is starting: wait for that to end", m.flash, key)
		assert.False(t, m.flashErr, key)
		assert.Equal(t, boardView, m.top().view, "%s opens nothing", key)
		assert.Equal(t, map[string]string{"#1": "start"}, m.pending, "%s starts nothing more", key)
		assert.Len(t, loadTasks(t, boardPath()), 1, "%s leaves the task on the Board", key)
	}

	next, more = m.Update(tuiClaudeDoneMsg{repo: "#1", box: "r-fix-1a2b", item: 1, err: errors.New("exit status 1"), stderr: "Creating r-fix-1a2b...\nError: no quota"})
	m = deliver(t, next.(tuiModel), more)
	assert.NotContains(t, m.pending, "#1", "the start is over")
	assert.NotContains(t, m.rows()[0].cells[4], "starting", "and the row stops saying it")
	assert.True(t, m.flashErr)
	assert.Contains(t, m.flash, "no quota")
}

// A start on a machine with no memory left for the box waits, for hours
// when nobody deletes one: a row that says "starting" all that time reads
// as stuck. It says the task waits for room, and why.
func TestTUIBoardStartWaitingForRoom(t *testing.T) {
	seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky test", State: board.Todo})
	withCloudProvider(t, "boxes")
	reg := t.TempDir()
	prevReg := boxrun.RegistryPath
	t.Cleanup(func() { boxrun.RegistryPath = prevReg })
	boxrun.RegistryPath = func() (string, error) { return filepath.Join(reg, "agents.json"), nil }
	m := openBoard(t)
	m.top().selected = "1"
	m, _ = press(t, m, "s")

	line := vm.RoomWait + "its 11 running boxes are given 88 GB of its 32 GB of memory, and the new one takes 8. Deleting or pausing a box makes room."
	next, _ := m.Update(tuiChildLineMsg{name: "#1", line: line, next: func() tea.Msg { return nil }})
	m = next.(tuiModel)
	assert.Equal(t, "◌ waiting for room · its 11 running boxes are given 88 GB of…", m.rows()[0].cells[4])

	// Room is made, and the start goes on: the row follows it.
	next, _ = m.Update(tuiChildLineMsg{name: "#1", line: "Creating r-fix-1a2b...", next: func() tea.Msg { return nil }})
	m = next.(tuiModel)
	assert.Equal(t, "◌ starting · Creating r-fix-1a2b...", m.rows()[0].cells[4])
}

// enter on a task whose agent is running attaches: that needs the
// terminal, so the screen is left for it, and nothing is pending.
func TestTUIBoardAttachLeavesTheScreen(t *testing.T) {
	withCloudProvider(t, "boxes")
	fakeRunBox(t)
	seedBoard(t, &board.Task{ID: 1, Repo: "acme/web", Task: "t", State: board.Active, Box: "web"})
	withRuns(t, boxrun.Run{Box: "web", Repo: "acme/web", Mux: "herdr"})
	m := openBoard(t)
	m.top().selected = "1"
	m, cmd := press(t, m, "enter")
	require.NotNil(t, cmd)
	assert.Empty(t, m.pending)
	assert.NotContains(t, m.View(), "starting")
}

// A task is done when its pull request is merged, without anyone saying
// so: the Board asks GitHub about the branches the box was on, since the
// box's own gh has no login when the token is only in the agent's
// environment, and its branch is main again after the merge. An agent
// still at work keeps the task doing, and so does one that has moved on
// to a newer branch; a done task whose agent opened another pull request
// is doing again.
func TestTUIBoardFollowsPR(t *testing.T) {
	saved := githubPR
	t.Cleanup(func() { githubPR = saved })
	answer := map[string]taskPR{
		"feat/a": {url: "https://github.com/o/r/pull/9", merged: true},
		"feat/b": {url: "https://github.com/o/r/pull/10", merged: true},
		"feat/c": {url: "https://github.com/o/r/pull/12"},
	}
	githubPR = func(_ context.Context, repo string, branches []string) (taskPR, error) {
		assert.Equal(t, "o/r", repo)
		work := 0
		for _, b := range branches {
			if b == "main" {
				continue
			}
			work++
			if pr, ok := answer[b]; ok {
				pr.last = work == 1
				return pr, nil
			}
		}
		return taskPR{}, nil
	}
	path := seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "merged", State: board.Active, Box: "r-a"},
		&board.Task{ID: 2, Repo: "o/r", Task: "merged, still at work", State: board.Active, Box: "r-b"},
		&board.Task{ID: 3, Repo: "o/r", Task: "asked for more", State: board.Done, Box: "r-c", PR: "https://github.com/o/r/pull/11"},
		&board.Task{ID: 4, Repo: "o/r", Task: "no pull request", State: board.Active, Box: "r-d"},
		&board.Task{ID: 5, Repo: "o/r", Task: "merged, then more on a new branch", State: board.Active, Box: "r-e"})
	m := openBoard(t)
	next, more := m.Update(tuiListMsg{resource: "runs", runs: []boxrun.Run{
		{Box: "r-a", Branch: "main", Status: "done", Branches: []string{"main", "feat/a"}},
		{Box: "r-b", Branch: "main", Status: "working", Branches: []string{"main", "feat/b"}},
		{Box: "r-c", Branch: "feat/c", Status: "done", Branches: []string{"feat/c", "main", "feat/old"}},
		{Box: "r-d", Branch: "feat/d", Status: "done", Branches: []string{"feat/d", "main"}},
		{Box: "r-e", Branch: "feat/more", Status: "done", Branches: []string{"feat/more", "main", "feat/a"}},
	}})
	m = deliver(t, next.(tuiModel), more)

	tasks := loadTasks(t, path)
	assert.Equal(t, board.Done, tasks[0].State, "merged and the agent stopped: done")
	assert.Equal(t, "https://github.com/o/r/pull/9", tasks[0].PR)
	assert.Equal(t, board.Active, tasks[1].State, "merged, but the agent is at work on something")
	assert.Equal(t, "https://github.com/o/r/pull/10", tasks[1].PR)
	assert.Equal(t, board.Active, tasks[2].State, "a new pull request, not merged: the task is open again")
	assert.Equal(t, "https://github.com/o/r/pull/12", tasks[2].PR)
	assert.Equal(t, board.Task{ID: 4, Repo: "o/r", Task: "no pull request", State: board.Active, Box: "r-d"}, *tasks[3])
	assert.Equal(t, board.Active, tasks[4].State, "its merged pull request is of an earlier branch")
	assert.Equal(t, "https://github.com/o/r/pull/9", tasks[4].PR)
	assert.Equal(t, "✔ done", m.rows()[0].cells[3], "and the Board shows it without waiting for the next tick")
	assert.Equal(t, "✔ #9", m.rows()[0].cells[6], "a merged pull request is told apart")
	assert.Equal(t, "pr-merged", m.rows()[0].colours[6])
	assert.Equal(t, "○ #12", m.rows()[2].cells[6], "from one still open")
	assert.Equal(t, "-", m.rows()[3].cells[6])
}

// A task is done when its agent says so and has ended its turn: no forge
// is asked, so this is the way for Azure DevOps and for a task with no
// pull request. Its turn merely ending is not that, and nor is the word
// while it is still at work. Once it said so, a pull request that is
// still open doesn't open the task again.
func TestTUIBoardTaskDoneByItsAgent(t *testing.T) {
	saved := githubPR
	t.Cleanup(func() { githubPR = saved })
	githubPR = func(context.Context, string, []string) (taskPR, error) {
		return taskPR{url: "https://github.com/o/r/pull/3", last: true}, nil // open, not merged
	}
	ado := "https://dev.azure.com/acme/web/_git/web"
	path := seedBoard(t,
		&board.Task{ID: 1, Repo: ado, Task: "said done", State: board.Active, Box: "r-a"},
		&board.Task{ID: 2, Repo: ado, Task: "its turn ended, no more", State: board.Active, Box: "r-b"},
		&board.Task{ID: 3, Repo: ado, Task: "said done, still at work", State: board.Active, Box: "r-c"},
		&board.Task{ID: 4, Repo: "o/r", Task: "said done, pull request open", State: board.Active, Box: "r-d", PR: "https://github.com/o/r/pull/2"})
	m := openBoard(t)
	next, more := m.Update(tuiListMsg{resource: "runs", runs: []boxrun.Run{
		{Box: "r-a", Status: "done", TaskDone: true},
		{Box: "r-b", Status: "done"},
		{Box: "r-c", Status: "working", TaskDone: true},
		{Box: "r-d", Status: "done", TaskDone: true, Branches: []string{"feat/d"}},
	}})
	m = deliver(t, next.(tuiModel), more)

	tasks := loadTasks(t, path)
	assert.Equal(t, board.Done, tasks[0].State, "its agent said so")
	assert.Equal(t, board.Active, tasks[1].State, "a turn that ended is your turn, not a finished task")
	assert.Equal(t, board.Active, tasks[2].State, "not before its turn ends")
	assert.Equal(t, board.Done, tasks[3].State, "the agent's word counts for more than an open pull request")
	assert.Equal(t, "https://github.com/o/r/pull/3", tasks[3].PR, "which the task still gets")
	assert.Equal(t, "✔ done", m.rows()[0].cells[3])
}

// A task's box is deleted some time after it is done, and its pull request
// may be merged or closed after that: the Board goes on asking about it by
// its number until it is merged, and leaves the task's state as it is.
func TestTUIBoardFollowsPRWithNoBox(t *testing.T) {
	withRuns(t) // before the stub below: it has one of its own
	var asked []int
	githubPRAt = func(_ context.Context, repo string, n int) (taskPR, error) {
		assert.Equal(t, "o/r", repo)
		asked = append(asked, n)
		url := fmt.Sprintf("https://github.com/o/r/pull/%d", n)
		return taskPR{url: url, merged: n == 1, closed: n == 2}, nil
	}
	done := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	pr := func(n int) string { return fmt.Sprintf("https://github.com/o/r/pull/%d", n) }
	path := seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "merged since", State: board.Done, Done: done, PR: pr(1), PRState: board.PROpen},
		&board.Task{ID: 2, Repo: "o/r", Task: "closed", State: board.Done, Done: done, PR: pr(2)},
		&board.Task{ID: 3, Repo: "o/r", Task: "known merged", State: board.Done, Done: done, PR: pr(3), PRState: board.PRMerged})
	m := openBoard(t)
	next, more := m.Update(tuiListMsg{resource: "runs"})
	m = deliver(t, next.(tuiModel), more)

	assert.Equal(t, []int{1, 2}, asked, "a merge is final: not asked about again")
	tasks := loadTasks(t, path)
	assert.Equal(t, board.PRMerged, tasks[0].PRState)
	assert.Equal(t, board.PRClosed, tasks[1].PRState)
	assert.Equal(t, board.Done, tasks[1].State)
	assert.True(t, tasks[0].Done.Equal(done), "done since when it was")
	assert.Equal(t, "✘ #2", m.rows()[1].cells[6])
}

// :vms says which task of the Board a VM is for, so a box is told from
// the others without going to the Board: the task's number and title in
// a TASK column, which the / filter looks through too, and on the VM's d
// page. A done task's box taken up again for another is the open task's.
// The file is read again on every tick while :vms shows, as on the
// Board, so a task started elsewhere shows up on its box.
func TestTUIVMsShowTheirTask(t *testing.T) {
	withCloudProvider(t, "boxes")
	seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "fix the bug in the login form, which is long enough to be cut", State: board.Active, Box: "db"},
		&board.Task{ID: 2, Repo: "o/r", Task: "old work", State: board.Done, Box: "web"},
		&board.Task{ID: 3, Repo: "o/r", Task: "new work", State: board.Active, Box: "web"},
		&board.Task{ID: 4, Repo: "o/r", Task: "not started", State: board.Todo},
	)
	m := listed(t, tuiFixture(), 160, 40)
	assert.NotContains(t, m.View(), "TASK", "no VM has a task: the column would only crowd the others")
	m.tasks = loadTasks(t, boardPath())
	assert.Contains(t, m.View(), "TASK")

	byName := map[string]tableRow{}
	for _, r := range m.rows() {
		byName[r.key] = r
	}
	assert.Equal(t, "#1 fix the bug in the login form…", byName["db"].cells[1], "the task's number and title, cut to the column")
	assert.Equal(t, map[int]string{1: "active"}, byName["db"].colours, "coloured by the task's state, as the Board's STATE is")
	assert.Equal(t, "#3 new work", byName["web"].cells[1], "the open task, not the done one the box had before")
	assert.Equal(t, "-", byName["booting"].cells[1], "no task on it")
	assert.Nil(t, byName["booting"].colours)
	assert.Equal(t, "running", byName["db"].cells[2], "STATE is still the VM's own")

	m.filter.SetValue("login")
	assert.Equal(t, "db", keys(m.rows()), "the filter finds a VM by its task")
	m.filter.SetValue("")

	m.top().selected = "db"
	m, _ = press(t, m, "d")
	require.Equal(t, pageText, m.top().kind)
	assert.Contains(t, m.View(), "Task:           #1 fix the bug in the login form, which is long enough to be cut (active)")
	m, _ = press(t, m, "esc")

	delete(m.loading, "board")
	m.refresh()
	assert.True(t, m.loading["board"], "the Board's file is read on every tick while :vms shows")
}
