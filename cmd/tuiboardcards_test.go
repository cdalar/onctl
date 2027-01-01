package cmd

import (
	"strings"
	"testing"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
)

// A row has one line for a task, so it cuts the title and leaves the
// task's text out. v shows the same tasks as cards, which have the room:
// the whole title, the text under it, the repo, pull request, box and
// harness, and what a working agent is at just now, in a word after its
// state. v again brings the rows back.
func TestTUIBoardCardsShowWhatARowCuts(t *testing.T) {
	long := "make the login test wait for the session cookie instead of sleeping"
	seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: long + "\nit fails one run in ten on CI", State: board.Todo, Harness: "pr-merge"},
		&board.Task{ID: 2, Repo: "o/r", Task: "bump Go", State: board.Active, Box: "r-bump", PR: "https://github.com/o/r/pull/5", Session: "Bump Go to 1.25"},
		&board.Task{ID: 3, Repo: "o/r", Task: "fix lint", State: board.Active, Box: "r-lint"},
	)
	withRuns(t, boxrun.Run{Box: "r-bump", Repo: "o/r", Status: "blocked"}, boxrun.Run{Box: "r-lint", Repo: "o/r", Status: "working", Activity: "Edit"})
	m := openBoard(t)
	assert.NotContains(t, m.View(), "instead of sleeping", "the row cuts the title")
	assert.NotContains(t, m.View(), "one run in ten")
	assert.NotContains(t, m.View(), "editing", "the rows have no room for what the agent is at")

	m, _ = press(t, m, "v")
	v := m.View()
	assert.NotContains(t, v, "HARNESS", "no column header over cards")
	for _, want := range []string{
		"instead of sleeping", "one run in ten", // #1: the title's end, and the text after it
		"no box yet", "pr-merge",
		"Bump Go to 1.25", "bump Go", // #2: the session's title, and the task it came from
		"asking you", "r-bump", "#5",
		"working · editing", // #3: its agent, and the tool it has in hand
	} {
		assert.Contains(t, v, want)
	}

	m, _ = press(t, m, "v")
	assert.Contains(t, m.View(), "HARNESS", "v again is the rows")
}

// activityWord turns what the box's hooks wrote -- their own word, or a
// tool's name -- into the one or two words a card has room for: a tool
// as what it does, an MCP tool as its server, so the word means something
// to someone who doesn't know Claude's tools by name. OpenCode names the
// same tools in lower case, and gets the same words.
func TestActivityWord(t *testing.T) {
	for raw, want := range map[string]string{
		"":                       "",
		"thinking":               "thinking",
		"Read":                   "reading",
		"Grep":                   "reading",
		"Edit":                   "editing",
		"Write":                  "editing",
		"Bash":                   "running",
		"WebFetch":               "browsing",
		"Agent":                  "delegating",
		"TodoWrite":              "planning",
		"mcp__github__create_pr": "github",
		"Skill":                  "skill",
		"bash":                   "running", // OpenCode's
		"edit":                   "editing",
		"glob":                   "reading",
		"webfetch":               "browsing",
		"task":                   "delegating",
	} {
		assert.Equal(t, want, activityWord(raw), raw)
	}
}

// The cards are the Board's rows drawn another way: a key on a card acts
// on that card's task, the filter narrows them, and the arrows move
// across a row of cards as well as down by one.
func TestTUIBoardCardsAreTheRows(t *testing.T) {
	var tasks []*board.Task
	for i := 1; i <= 7; i++ {
		tasks = append(tasks, &board.Task{ID: i, Repo: "o/r", Task: "task " + string(rune('a'+i-1)), State: board.Todo})
	}
	seedBoard(t, tasks...)
	m := openBoard(t) // 160 wide: three cards across
	m, _ = press(t, m, "v")
	assert.Equal(t, 3, m.boardCols())
	at := func() string { return m.currentRow().key }

	assert.Equal(t, "1", at())
	m, _ = press(t, m, "right")
	assert.Equal(t, "2", at())
	m, _ = press(t, m, "j")
	assert.Equal(t, "5", at(), "down is the card below, not the next one")
	m, _ = press(t, m, "j")
	assert.Equal(t, "7", at(), "the last row is short: down from above its gap ends on the last card")
	m, _ = press(t, m, "left")
	assert.Equal(t, "6", at())
	m, _ = press(t, m, "k")
	assert.Equal(t, "3", at())

	m, _ = press(t, m, "ctrl+d")
	if assert.NotNil(t, m.dialog) {
		assert.Equal(t, "Delete #3?", m.dialog.title, "ctrl-d is about the selected card's task")
	}
	m, _ = press(t, m, "esc")

	m.filter.SetValue("task f")
	assert.Contains(t, m.View(), "task f")
	assert.NotContains(t, m.View(), "task a", "/ narrows the cards")
}

// With more cards than fit, the Board scrolls as the table does: the
// cards stay put while the selected one is on screen, and move only when
// it leaves.
func TestTUIBoardCardsWindowStaysWhileCardFits(t *testing.T) {
	var tasks []*board.Task
	for i := 1; i <= 4; i++ {
		tasks = append(tasks, &board.Task{ID: i, Repo: "o/r", Task: "task-" + string(rune('a'+i-1)), State: board.Todo})
	}
	seedBoard(t, tasks...)
	withRuns(t)
	m := listed(t, tuiFixture(), 52, 40) // one card across
	m = deliver(t, m, m.openView(boardView))
	m, _ = press(t, m, "v")
	const inner = 1 + 2*boardCardH // two cards fit
	shown := func() string {
		_, lines := m.boardCardsView(50, inner)
		return strings.Join(lines, "\n")
	}
	m, _ = press(t, m, "G")
	assert.Contains(t, shown(), "task-d")
	assert.NotContains(t, shown(), "task-b")

	m, _ = press(t, m, "k")
	assert.Contains(t, shown(), "task-d", "the cards must not move while the selected one is on screen")
	assert.NotContains(t, shown(), "task-b")

	m, _ = press(t, m, "k")
	assert.Contains(t, shown(), "task-b", "past the top, the Board scrolls")
}

// A selected card's border must not be bold: bold box-drawing characters
// come out narrower than their cell in some fonts (xterm.js on
// onctl.sh/play draws them from the font), and the border breaks into
// dashes. It keeps the title's aqua to show the selection.
func TestSelectedCardBorderNotBold(t *testing.T) {
	if selectedBorder.GetBold() {
		t.Error("selectedBorder is bold")
	}
	if selectedBorder.GetForeground() != k9s.title.GetForeground() {
		t.Errorf("selectedBorder is %v, want the title's colour %v", selectedBorder.GetForeground(), k9s.title.GetForeground())
	}
}
