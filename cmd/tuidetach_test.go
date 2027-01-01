package cmd

import (
	"testing"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// realDetachNoticeOff is detachNoticeOff as the tui has it. Every other
// test goes straight into a session: the notice is turned off for them,
// whatever the home directory they run in says.
var realDetachNoticeOff = detachNoticeOff

func init() { detachNoticeOff = func() bool { return true } }

// detachBoard is the Board with one task whose agent is running, the
// notice read from an empty ~/.onctl.
func detachBoard(t *testing.T) tuiModel {
	t.Helper()
	withAgentConfig(t)
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	prevHome, prevOff := onctlHome, detachNoticeOff
	onctlHome = func() (string, error) { return dir, nil }
	detachNoticeOff = realDetachNoticeOff
	t.Cleanup(func() { onctlHome, detachNoticeOff = prevHome, prevOff })
	seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "bump Go", State: board.Active, Box: "r-bump"})
	withRuns(t, boxrun.Run{Box: "r-bump", Repo: "o/r", Status: "working"})
	return openBoard(t)
}

// Nobody is taken into a session without having been told the way out;
// esc stays on the Board, and the notice comes again next time.
func TestTUIDetachNoticeComesBeforeTheSession(t *testing.T) {
	m, _ := press(t, detachBoard(t), "enter")

	require.NotNil(t, m.dialog)
	assert.Empty(t, m.attaching, "not gone in yet")
	view := m.View()
	assert.Contains(t, view, "Ctrl-q")
	assert.Contains(t, view, "don't show again")

	m, cmd := press(t, m, "esc")
	assert.Nil(t, m.dialog)
	assert.Nil(t, cmd)
	assert.Empty(t, m.attaching)

	m, _ = press(t, m, "enter")
	require.NotNil(t, m.dialog, "shown again")
	m, cmd = press(t, m, "enter")
	assert.Nil(t, m.dialog)
	assert.Equal(t, "r-bump", m.attaching, "enter goes in")
	assert.NotNil(t, cmd)
	assert.False(t, detachNoticeOff(), "going in doesn't turn it off")
}

// "Don't show again" goes in, and from then on enter goes straight there,
// in a later run of the tui too.
func TestTUIDetachNoticeDontShowAgain(t *testing.T) {
	m := detachBoard(t)
	asked, _ := press(t, m, "enter")
	gone, cmd := press(t, asked, "d")
	assert.Equal(t, "r-bump", gone.attaching)
	assert.NotNil(t, cmd)
	assert.True(t, detachNoticeOff())

	again, _ := press(t, m, "enter")
	assert.Nil(t, again.dialog)
	assert.Equal(t, "r-bump", again.attaching)
}
