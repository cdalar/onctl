package cmd

import (
	"strings"
	"testing"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func restartTUI(t *testing.T, provider string) (tuiModel, *restartFake) {
	t.Helper()
	withCloudProvider(t, provider)
	f := &restartFake{broken: "broken"}
	f.vms = []cloud.Vm{
		{Name: "up", Provider: "fc", Status: "running"},
		{Name: "gone", Provider: "fc", Status: "dead"},
		{Name: "broken", Provider: "fc", Status: "dead"},
	}
	f.paused = []cloud.Vm{{Name: "asleep", Provider: "fc", Status: "paused"}}
	m := listed(t, &f.tuiFakeProvider, 160, 40)
	m.c = box.Wrap(provider, f)
	return m, f
}

// A dead VM has nothing to lose, so ctrl-r brings it back at once.
func TestTUIRestart_DeadAtOnce(t *testing.T) {
	m, f := restartTUI(t, "fc")
	m.top().selected = "gone"
	m, cmd := press(t, m, "ctrl+r")
	assert.Nil(t, m.dialog)
	assert.Equal(t, "restart", m.pending["gone"])
	assert.Contains(t, m.View(), "restarting")
	require.NotNil(t, hasAction(cmd))
	assert.Equal(t, "restart gone", strings.Join(f.calls, ","))

	// Pressed again while it is at it, it isn't restarted twice.
	m, cmd = press(t, m, "ctrl+r")
	assert.True(t, m.flashErr)
	assert.Nil(t, hasAction(cmd))
	assert.Len(t, f.calls, 1)
}

// A VM under the egress proxy comes back without a network after a host
// reboot: shown as plainly restarted, it would look broken for no reason.
func TestTUIRestart_EgressProxy(t *testing.T) {
	m, _ := restartTUI(t, "fc")
	m.vm("gone").EgressProxy = true
	m.top().selected = "gone"
	_, cmd := press(t, m, "ctrl+r")
	assert.Contains(t, hasAction(cmd).result, "no network")
}

// A running or a paused VM loses its memory to a restart, so a stray key
// must not do it.
func TestTUIRestart_AsksFirst(t *testing.T) {
	for _, name := range []string{"up", "asleep"} {
		m, f := restartTUI(t, "fc")
		m.top().selected = name
		m, cmd := press(t, m, "ctrl+r")
		require.NotNil(t, m.dialog, name)
		assert.Nil(t, hasAction(cmd))
		assert.Contains(t, m.View(), "Restart "+name+"?")
		m, _ = press(t, m, "esc")
		assert.Empty(t, f.calls, name)

		m, _ = press(t, m, "ctrl+r")
		_, cmd = press(t, m, "y")
		require.NotNil(t, hasAction(cmd))
		assert.Equal(t, "restart "+name, strings.Join(f.calls, ","))
	}
}

// Why a restart failed has to be seen.
func TestTUIRestart_Failure(t *testing.T) {
	m, _ := restartTUI(t, "fc")
	m.top().selected = "broken"
	m, cmd := press(t, m, "ctrl+r")
	next, _ := m.Update(*hasAction(cmd))
	m = next.(tuiModel)
	assert.Contains(t, m.View(), "no rootfs")
	assert.Empty(t, m.pending)
}

// Providers without restart say so before asking anything.
func TestTUIRestart_Unsupported(t *testing.T) {
	m := listed(t, tuiFixture(), 160, 40)
	withCloudProvider(t, "hetzner")
	m.top().selected = "web"
	m, _ = press(t, m, "ctrl+r")
	assert.True(t, m.flashErr)
	assert.Contains(t, m.View(), "only fc")
}

// r is redo, on the Board: on a VM it does nothing (one set of keys).
func TestTUIRestart_NotOnR(t *testing.T) {
	m, f := restartTUI(t, "fc")
	m.top().selected = "gone"
	m, cmd := press(t, m, "r")
	assert.Nil(t, cmd)
	assert.Nil(t, m.dialog)
	assert.Empty(t, f.calls)
}
