package cmd

import (
	"testing"

	"github.com/cdalar/onctl/pkg/board"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
)

// Bare onctl opens on the Board: the tasks are what onctl is for, so
// there is no page of tiles to go through first. The Board is under
// every other view -- esc from one comes back to it, esc on it stays,
// and q there quits.
func TestTUIOpensOnTheBoard(t *testing.T) {
	seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "fix the bug", State: board.Todo})
	withRuns(t)
	m := listed(t, tuiFixture(), 140, 40)
	m.goBoard()                 // as runTUI opens bare onctl
	statusChanged <- struct{}{} // Init's tick comes back at once, not in 15 seconds
	m = deliver(t, m, m.Init())
	assert.Equal(t, boardView, m.top().view)
	assert.Len(t, m.pages, 1)
	assert.Contains(t, m.View(), "fix the bug", "the tasks are listed without a key pressed")
	assert.NotContains(t, m.View(), "Home")

	m, _ = press(t, m, "esc")
	assert.Equal(t, boardView, m.top().view, "esc on the Board stays on the Board")
	assert.Len(t, m.pages, 1)

	m, _ = press(t, m, ":")
	m = typeIn(t, m, "vms")
	m, _ = press(t, m, "enter")
	assert.Equal(t, vmsView, m.top().view)
	assert.Contains(t, m.View(), "web")
	m, _ = press(t, m, "esc")
	assert.Equal(t, boardView, m.top().view, "esc from any view reaches the Board in one step")
	assert.Len(t, m.pages, 1)

	m, _ = press(t, m, ":")
	m = typeIn(t, m, "board")
	m, _ = press(t, m, "enter")
	assert.Len(t, m.pages, 1, ":board on the Board opens no second one")

	_, cmd := press(t, m, "q")
	assert.NotNil(t, cmd, "q on the Board quits")
}

// Before a provider is picked there are no boxes to make, so the
// provider pick has no Board under it to go back to.
func TestTUINoBoardBeforeAProvider(t *testing.T) {
	m := newTUI(nil)
	m.picking = true
	m.pages = []page{{kind: pageTable, view: providersView}}
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "provider")
	m, _ = press(t, m, "enter")
	m, _ = press(t, m, "esc")
	assert.Equal(t, providersView, m.top().view)
}

// Settings isn't a place like the others: , opens it over whatever page
// you're on -- the Board, a view, a text page -- with esc coming back to
// that page. :settings does the same. The header carries what it sets
// that you want to see everywhere.
func TestTUISettingsOverThePage(t *testing.T) {
	m := listed(t, tuiFixture(), 140, 40)
	m.goBoard()
	assert.Regexp(t, `Agent:\s+claude-code`, m.View())
	assert.Contains(t, m.View(), "<,>")

	m, _ = press(t, m, ",")
	assert.Equal(t, settingsView, m.top().view)
	m, _ = press(t, m, ",")
	assert.Len(t, m.pages, 2, ", on Settings opens no second one")
	m, _ = press(t, m, "esc")
	assert.Equal(t, boardView, m.top().view)

	_ = m.openView(vmsView)
	m, _ = press(t, m, ",")
	assert.Equal(t, settingsView, m.top().view)
	m, _ = press(t, m, "esc")
	assert.Equal(t, vmsView, m.top().view, "esc comes back to the view , was pressed on")

	m, _ = press(t, m, ":")
	m = typeIn(t, m, "settings")
	m, _ = press(t, m, "enter")
	assert.Equal(t, settingsView, m.top().view)
	m, _ = press(t, m, "esc")
	assert.Equal(t, vmsView, m.top().view, ":settings is , too")
}

// ctrl-t did switch between the VMs and the agents; with one Board it
// does nothing, wherever you are.
func TestTUINoCtrlT(t *testing.T) {
	m := listed(t, tuiFixture(), 140, 40)
	_ = m.openView(vmsView)
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	m = next.(tuiModel)
	assert.Equal(t, vmsView, m.top().view)

	m = newTUI(nil)
	m.picking = true
	m.pages = []page{{kind: pageTable, view: providersView}}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	m = next.(tuiModel)
	assert.Equal(t, providersView, m.top().view)
}

// One set of keys (docs/plans/tui-simplification.md, §2): a key on a
// row means the same thing in every table, or nothing, so `r` can't be
// run on one table, retry on the next and resume on a third. Every
// view's hotkeys -- the header and ? read them -- are held to rowKeys;
// a new view giving an existing key another meaning fails here. enter
// is each view's own: the shell on VMs, the task's agent on the Board,
// which is why both have d for a row's details.
func TestTUIOneSetOfKeys(t *testing.T) {
	for _, v := range append(tuiViews, providersView) {
		seen := map[string]bool{}
		for _, h := range v.hotkeys {
			assert.False(t, seen[h.key], "%s: %s twice", v.name, h.key)
			seen[h.key] = true
			switch {
			case h.key == "enter":
			default:
				want, ok := rowKeys[h.key]
				if own := boardKeys[h.key]; v == boardView && own != "" {
					want, ok = own, true
				}
				if !ok {
					t.Errorf("%s: %s (%s) isn't one of the row keys", v.name, h.key, h.label)
				} else if h.label != want {
					t.Errorf("%s: %s is %q, want %q, as on every table", v.name, h.key, h.label, want)
				}
			}
		}
	}
	// The common keys are the same everywhere, and no view takes one.
	for _, h := range commonHotkeys {
		for _, v := range tuiViews {
			for _, k := range v.hotkeys {
				assert.NotEqual(t, h.key, k.key, "%s takes the common %s", v.name, h.key)
			}
		}
	}
}

// A new fc host failed a task's start one missing thing at a time, each
// after the task was written. The Board says all of them when the tui
// opens, in either layout, keeps them in view on a narrow screen by
// wrapping, and drops the notice on the refresh after they are fixed. A
// host that is ready has none.
func TestTUIBoardSaysWhatTheHostLacks(t *testing.T) {
	old, oldProvider := hostProblems, cloudProvider
	t.Cleanup(func() { hostProblems, cloudProvider = old, oldProvider })
	cloudProvider = "fc"
	problems := []string{
		"onctl isn't running as root: quit, then sudo -i and onctl.",
		"no kernel at /opt/fc/images/vmlinux: get boxctl-kernel and unpack it there, which is a long line that has to wrap",
	}
	hostProblems = func() []string { return problems }
	seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "fix the bug", State: board.Todo})
	withRuns(t)

	m := listed(t, tuiFixture(), 80, 40)
	m = deliver(t, m, m.openView(boardView))
	for _, layout := range []string{"rows", "cards"} {
		v := m.View()
		assert.Contains(t, v, "This host can't make fc boxes yet:", layout)
		assert.Contains(t, v, "isn't running as root", layout)
		assert.Contains(t, v, "has to wrap", "%s: a long line wraps instead of being cut off", layout)
		assert.Contains(t, v, "fix the bug", "%s: the tasks are still there", layout)
		m, _ = press(t, m, "v")
	}

	problems = nil // fixed in another terminal
	m, _ = press(t, m, "R")
	assert.NotContains(t, m.View(), "This host can't make")
}
