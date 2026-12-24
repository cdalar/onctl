package cmd

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
)

// Bare onctl opens on Home: one place, a tile per view with what's going
// on there -- no sides to pick first, nothing to switch between.
func TestTUIHomeIsTheOnePlace(t *testing.T) {
	m := listed(t, tuiFixture(), 140, 40)
	m.goHome() // as runTUI opens bare onctl
	v := m.View()
	for _, ht := range homeTiles {
		assert.Contains(t, v, ":"+ht.view.name, "every view is a tile on Home")
	}
	assert.Contains(t, v, m.vmCounts(), "the VMs tile counts the listed VMs")
	assert.NotContains(t, v, ":images")
	assert.NotContains(t, v, ":sizes")
	assert.NotContains(t, v, "ctrl-t")
	assert.Equal(t, homeTiles[0].view, boardView, "the Board comes first: an agent's work starts from a task")
	assert.NotContains(t, v, ":"+reposView.name, "the repos are the Board's n, not a view of their own")

	// Opening Home lists nothing over ssh: the runs are polled once
	// the Board is opened.
	assert.False(t, m.loading["runs"])
}

// Home opens its views, esc from a view comes back to it, esc on Home
// stays there, and q there quits.
func TestTUIHome(t *testing.T) {
	m := listed(t, tuiFixture(), 140, 40)
	m.goHome()
	m, _ = press(t, m, "G") // the last tile: VMs
	m, _ = press(t, m, "enter")
	assert.Equal(t, vmsView, m.top().view)
	assert.Contains(t, m.View(), "web")
	m, _ = press(t, m, "esc")
	assert.Equal(t, pageHome, m.top().kind)
	m, _ = press(t, m, "esc")
	assert.Equal(t, pageHome, m.top().kind, "esc on Home stays on Home")
	assert.Len(t, m.pages, 1)

	m, _ = press(t, m, ":")
	m = typeIn(t, m, "board")
	m, _ = press(t, m, "enter")
	assert.Equal(t, boardView, m.top().view)
	m, _ = press(t, m, "esc")
	assert.Equal(t, pageHome, m.top().kind, "esc from any table reaches Home in one step")

	_, cmd := press(t, m, "q")
	assert.NotNil(t, cmd, "q on Home quits")
}

// Settings isn't a place like the others: no tile on Home, and , opens
// it over whatever page you're on -- Home, a view, a text page -- with
// esc coming back to that page, not to Home. :settings does the same. The
// header carries what it sets that you want to see everywhere.
func TestTUISettingsOverThePage(t *testing.T) {
	m := listed(t, tuiFixture(), 140, 40)
	m.goHome()
	for _, ht := range homeTiles {
		assert.NotEqual(t, settingsView, ht.view, "no Settings tile")
	}
	assert.Regexp(t, `Agent:\s+claude-code`, m.View())
	assert.Contains(t, m.View(), "<,>")

	m, _ = press(t, m, ",")
	assert.Equal(t, settingsView, m.top().view)
	m, _ = press(t, m, ",")
	assert.Len(t, m.pages, 2, ", on Settings opens no second one")
	m, _ = press(t, m, "esc")
	assert.Equal(t, pageHome, m.top().kind)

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

// ctrl-t did switch between the VMs and the agents; with one Home it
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
// is each view's own; d (describe) is the VMs' only, where enter is the
// shell.
func TestTUIOneSetOfKeys(t *testing.T) {
	for _, v := range append(tuiViews, providersView) {
		seen := map[string]bool{}
		for _, h := range v.hotkeys {
			assert.False(t, seen[h.key], "%s: %s twice", v.name, h.key)
			seen[h.key] = true
			switch {
			case h.key == "enter":
			case h.key == "d" && v != vmsView:
				t.Errorf("%s: d is the VMs' describe only; enter opens a row's details", v.name)
			default:
				want, ok := rowKeys[h.key]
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

// Home scrolls as the tables do: up from the last tile moves the
// selection, and the tiles stay put while the selected one is on screen.
func TestTUIHomeWindowStaysWhileTileFits(t *testing.T) {
	// Three tiles, so that two rows fit and one is left to scroll to.
	tiles := homeTiles
	t.Cleanup(func() { homeTiles = tiles })
	homeTiles = append([]homeTile{{settingsView, "Settings", "setting"}}, tiles...)
	m := listed(t, tuiFixture(), 40, 40) // one tile across
	m.goHome()
	const inner = 1 + 2*homeTileH // two tile rows fit
	shown := func() string {
		_, lines := m.homeView(38, inner)
		return strings.Join(lines, "\n")
	}
	m, _ = press(t, m, "G")
	assert.Contains(t, shown(), ":"+vmsView.name)
	assert.NotContains(t, shown(), ":"+settingsView.name)

	m, _ = press(t, m, "k")
	assert.Contains(t, shown(), ":"+vmsView.name, "the tiles must not move while the selected one is on screen")
	assert.NotContains(t, shown(), ":"+settingsView.name)

	m, _ = press(t, m, "k")
	assert.Contains(t, shown(), ":"+settingsView.name, "past the top, Home scrolls")
}

// A new fc host failed a task's start one missing thing at a time, each
// after the task was written. Home says all of them when the tui opens,
// keeps them in view on a narrow screen by wrapping, and drops the notice
// on the refresh after they are fixed. A host that is ready has none.
func TestTUIHomeSaysWhatTheHostLacks(t *testing.T) {
	old, oldProvider := hostProblems, cloudProvider
	t.Cleanup(func() { hostProblems, cloudProvider = old, oldProvider })
	cloudProvider = "fc"
	problems := []string{
		"onctl isn't running as root: quit, then sudo -i and onctl.",
		"no kernel at /opt/fc/images/vmlinux: get boxctl-kernel and unpack it there, which is a long line that has to wrap",
	}
	hostProblems = func() []string { return problems }

	m := listed(t, tuiFixture(), 80, 40)
	m.goHome()
	v := m.View()
	assert.Contains(t, v, "This host can't make fc boxes yet:")
	assert.Contains(t, v, "isn't running as root")
	assert.Contains(t, v, "has to wrap", "a long line wraps instead of being cut off")
	assert.Contains(t, v, ":"+boardView.name, "the tiles are still there")

	problems = nil // fixed in another terminal
	m, _ = press(t, m, "R")
	assert.NotContains(t, m.View(), "This host can't make")
}
