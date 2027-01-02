package cmd

import (
	"strings"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// d on a task opens its details: the whole of its text, which the row
// cuts off at boardTaskWidth, with what the Board knows of the task --
// its repo, state, agent, box, pull request and harness. The page
// follows the Board's data: what the agent is at changes with the row.
// A task not yet on a box says so, and d works while a task is being
// started, where the keys that would act on its box don't.
func TestTUIBoardDescribe(t *testing.T) {
	useOnctlHome(t)
	long := "fix the bug in the parser that drops the last line of a file without a newline at its end\n\nIt shows on `onctl board ls`.\nSee #12."
	done := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: long, State: board.Active, Box: "r-work", PR: "https://github.com/o/r/pull/7", Harness: "strict", Model: "claude-fable-5-1", Created: done.Add(-time.Hour)},
		&board.Task{ID: 2, Repo: "o/r", Task: "not started", State: board.Todo},
		&board.Task{ID: 3, Repo: "o/r", Task: "", State: board.Done, Box: "r-gone", Done: done},
	)
	withRuns(t, boxrun.Run{Box: "r-work", Status: "working", Activity: "Edit"})
	m := openBoard(t)
	require.Equal(t, "r-work", m.boardTask("1").Box)
	assert.Contains(t, m.View(), "<d>", "the header offers it")

	next, cmd, ok := m.handleBoardKey("d")
	require.True(t, ok)
	assert.Nil(t, cmd, "nothing is asked of the box")
	m = next.(tuiModel)
	top := m.top()
	require.Equal(t, pageText, top.kind)
	assert.Equal(t, "#1", top.title)
	text := strings.Join(top.lines, "\n")
	assert.Contains(t, text, "Repo:     o/r")
	assert.Contains(t, text, "State:    ◐ active")
	assert.Contains(t, text, "Agent:    ● working · editing")
	assert.Contains(t, text, "Box:      r-work")
	assert.Contains(t, text, "PR:       https://github.com/o/r/pull/7", "the whole URL, not the row's label")
	assert.Contains(t, text, "Harness:  strict")
	assert.Contains(t, text, "Model:    claude-fable-5-1")
	assert.Contains(t, text, "Log:      nothing kept on this machine yet")
	assert.Contains(t, text, "without a newline at its end", "the row cuts the text off; the page doesn't")
	assert.Contains(t, text, "It shows on `onctl board ls`.\nSee #12.", "the lines after the first, as typed")
	assert.NotContains(t, text, "Title:", "the agent hasn't titled it")

	// The page follows the Board: the agent's turn ends, the row says so,
	// and so does the page.
	withRuns(t, boxrun.Run{Box: "r-work", Status: "done"})
	m = deliver(t, m, m.list("runs"))
	m.refreshPages()
	assert.Contains(t, strings.Join(m.top().lines, "\n"), "Agent:    ▲ your turn")
	m.pop()

	m.move(1) // #2
	next, _, ok = m.handleBoardKey("d")
	require.True(t, ok)
	m = next.(tuiModel)
	require.Equal(t, pageText, m.top().kind)
	text = strings.Join(m.top().lines, "\n")
	assert.Contains(t, text, "State:    ○ todo")
	assert.Contains(t, text, "Box:      no box yet")
	assert.NotContains(t, text, "Agent:", "none yet")
	assert.NotContains(t, text, "Log:", "it was never on a box")
	m.pop()

	m.move(1) // #3
	next, _, ok = m.handleBoardKey("d")
	require.True(t, ok)
	m = next.(tuiModel)
	text = strings.Join(m.top().lines, "\n")
	assert.Contains(t, text, "State:    ✔ done, "+stamp(done))
	assert.Contains(t, text, noTask, "a session with nothing asked of the agent")
	m.pop()

	// A task on its way to a box can be looked at, while enter must wait.
	m.move(-2) // #1
	m.pending["#1"] = "start"
	next, _, ok = m.handleBoardKey("enter")
	require.True(t, ok)
	m = next.(tuiModel)
	assert.Equal(t, pageTable, m.top().kind)
	assert.Contains(t, m.flash, "#1 is starting")
	next, _, ok = m.handleBoardKey("d")
	require.True(t, ok)
	m = next.(tuiModel)
	require.Equal(t, pageText, m.top().kind)
	assert.Contains(t, strings.Join(m.top().lines, "\n"), "Agent:    ◌ starting")
}

// The details page is where you look to see what a task is running on,
// without going to :vms and finding its box there: the agent's run on
// the box (branch, directory, multiplexer) and the VM itself, its size
// (Type) included. A task whose box the provider doesn't list has no VM
// to describe, and one the box didn't answer for has no run.
func TestTUIBoardDescribeShowsTheRunAndTheVM(t *testing.T) {
	useOnctlHome(t)
	seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "on a listed vm", State: board.Active, Box: "web"},
		&board.Task{ID: 2, Repo: "o/r", Task: "its box is gone", State: board.Active, Box: "r-gone"},
	)
	withRuns(t, boxrun.Run{Box: "web", Status: "working", Branch: "fix/parser", Dir: "/root/r", Mux: "herdr", Attached: true})
	m := openBoard(t)

	next, _, ok := m.handleBoardKey("d")
	require.True(t, ok)
	m = next.(tuiModel)
	text := strings.Join(m.top().lines, "\n")
	assert.Contains(t, text, "Run:\n  Branch:         fix/parser\n  Dir:            /root/r\n  Mux:            herdr\n  Attached:       yes")
	assert.Contains(t, text, "VM:\n  Name:           web")
	assert.Contains(t, text, "  Type:           cpx21", "the VM's size")
	assert.Contains(t, text, "  Image:          ubuntu-24.04")
	assert.Contains(t, text, "  Public IP:      1.2.3.4")
	assert.Less(t, strings.Index(text, "VM:"), strings.Index(text, "on a listed vm"), "the task's text stays last")
	m.pop()

	m.move(1) // #2
	next, _, ok = m.handleBoardKey("d")
	require.True(t, ok)
	m = next.(tuiModel)
	text = strings.Join(m.top().lines, "\n")
	assert.NotContains(t, text, "Run:")
	assert.NotContains(t, text, "VM:")
}
