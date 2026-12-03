package cmd

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/assert"
)

func ctrlT(t *testing.T, m tuiModel) (tuiModel, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	return next.(tuiModel), cmd
}

// Bare onctl opens on the split: the VM work and the agent work, each a
// tile with what's going on there, and each side's home under it.
func TestTUISplit(t *testing.T) {
	m := listed(t, tuiFixture(), 140, 40)
	m.goHome() // as tuiCmd opens bare onctl
	m.goTop()
	v := m.View()
	assert.Contains(t, v, "VMs")
	assert.Contains(t, v, "Agents")
	assert.Contains(t, v, m.vmCounts(), "the VMs tile counts the listed VMs")
	assert.Contains(t, v, "the runs are polled once you open :runs")
	assert.Contains(t, v, "<home>")

	// enter opens the VMs side's home: a tile per VM view.
	m, _ = press(t, m, "enter")
	assert.False(t, m.atTop)
	assert.Equal(t, vmsApp, m.app)
	assert.Equal(t, pageHome, m.top().kind)
	for _, ht := range vmsApp.tiles {
		assert.Contains(t, m.View(), ":"+ht.view.name)
	}
	assert.NotContains(t, m.View(), ":runs", "agent views aren't on the VMs side")

	// esc on a side's home goes back up to the split.
	m, _ = press(t, m, "esc")
	assert.True(t, m.atTop)

	// right, enter: the agents side, with only the agent views.
	m, _ = press(t, m, "right")
	m, cmd := press(t, m, "enter")
	assert.Equal(t, agentsApp, m.app)
	assert.Nil(t, cmd, "entering the agents side lists nothing: the runs are polled over ssh")
	assert.False(t, m.loading["runs"])
	assert.Contains(t, m.View(), ":runs")
	assert.Contains(t, m.View(), ":repos")
	assert.NotContains(t, m.View(), ":images")
}

// A side's home opens its views, esc from a view comes back to it, and q
// there quits.
func TestTUIHome(t *testing.T) {
	m := listed(t, tuiFixture(), 140, 40)
	m.goHome()
	m, _ = press(t, m, "enter") // the first tile: :vms
	assert.Equal(t, vmsView, m.top().view)
	assert.Contains(t, m.View(), "web")
	m, _ = press(t, m, "esc")
	assert.Equal(t, pageHome, m.top().kind)

	m, _ = press(t, m, "right")
	m, _ = press(t, m, "enter") // :images
	assert.Equal(t, imagesView, m.top().view)
	m, _ = press(t, m, "q") // q on a view goes back
	assert.Equal(t, pageHome, m.top().kind)
	_, cmd := press(t, m, "q") // and quits on home
	assert.NotNil(t, cmd)
}

// ctrl-t switches sides from anywhere, each left where it was; a view of
// the other side at the : prompt switches to that side.
func TestTUISwitchSides(t *testing.T) {
	m := listed(t, tuiFixture(), 140, 40)
	_ = m.openView(imagesView)
	m, _ = ctrlT(t, m)
	assert.Equal(t, agentsApp, m.app)
	assert.Equal(t, pageHome, m.top().kind)
	m, _ = ctrlT(t, m)
	assert.Equal(t, vmsApp, m.app)
	assert.Equal(t, imagesView, m.top().view, "the VMs side is where it was left")

	m, _ = press(t, m, ":")
	m = typeIn(t, m, "runs")
	m, _ = press(t, m, "enter")
	assert.Equal(t, agentsApp, m.app)
	assert.Equal(t, runsView, m.top().view)
	assert.True(t, strings.Contains(m.View(), "<agents>") || strings.Contains(m.View(), "<runs>"))
	m, _ = press(t, m, "esc")
	assert.Equal(t, pageHome, m.top().kind, "esc from :runs is the agents' home")

	m, _ = press(t, m, ":")
	m = typeIn(t, m, "home")
	m, _ = press(t, m, "enter")
	assert.True(t, m.atTop)
}

// Before a provider is picked there are no sides to switch to.
func TestTUIPickingStaysOnProviders(t *testing.T) {
	m := newTUI(nil)
	m.picking = true
	m.pages = []page{{kind: pageTable, view: providersView, sortCol: -1}}
	m, _ = ctrlT(t, m)
	assert.Equal(t, providersView, m.top().view)
	assert.False(t, m.atTop)
}
