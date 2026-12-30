package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// useOnctlHome gives the test a ~/.onctl of its own.
func useOnctlHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	prev := onctlHome
	onctlHome = func() (string, error) { return dir, nil }
	t.Cleanup(func() { onctlHome = prev })
	return dir
}

// keepConversation writes a conversation as saved from box.
func keepConversation(t *testing.T, box, id string) {
	t.Helper()
	dir := filepath.Join(conversationDir(box), "-root-r")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte("{}\n"), 0o600))
}

// What matters of a task is its conversation, not the box it was had on.
// A task whose box is gone, with its conversation kept here, doesn't
// read as lost: it says saved, and starting it makes a new box that
// carries on with that conversation instead of saying the task again
// from the start. The conversation goes with the task to its new box. A
// task with nothing kept still says its box is gone.
func TestTUIBoardCarriesOnWithASavedConversation(t *testing.T) {
	useOnctlHome(t)
	path := seedBoard(t,
		&board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky test", State: board.Doing, Box: "r-old-1a2b"},
		&board.Task{ID: 2, Repo: "o/r", Task: "bump Go", State: board.Doing, Box: "r-lost-3c4d"},
	)
	keepConversation(t, "r-old-1a2b", "11111111-aaaa")
	withCloudProvider(t, "hetzner")
	reg := t.TempDir()
	prevReg := boxrun.RegistryPath
	t.Cleanup(func() { boxrun.RegistryPath = prevReg })
	boxrun.RegistryPath = func() (string, error) { return filepath.Join(reg, "agents.json"), nil }
	m := openBoard(t)

	assert.Equal(t, "‖ saved", m.rows()[0].cells[4], "the box is gone, the conversation isn't")
	assert.Equal(t, "✘ box gone", m.rows()[1].cells[4], "nothing was kept of this one")

	m.top().selected = "1"
	m, cmd := press(t, m, "r")
	require.NotNil(t, cmd)
	assert.False(t, m.flashErr, m.flash)
	box := loadTasks(t, path)[0].Box
	require.NotEqual(t, "r-old-1a2b", box, "a new box")
	assert.Equal(t, "11111111-aaaa", savedConversation(box), "the conversation is the new box's now")
	assert.Empty(t, savedConversation("r-old-1a2b"))

	// The new box's agent resumes it: no first message to start over with.
	line := strings.Join(withConversation(sessionArgs("o/r", box, "fix the flaky test", ""), conversationDir(box)), " ")
	assert.Contains(t, line, "--conversation "+conversationDir(box))
	assert.NotContains(t, line, "--prompt")
	assert.Contains(t, line, "--harness", "it still works under the task's harness")
}

// The conversation is copied from a box whenever its agent stops for
// you, the first time it is seen waiting included: that is when there is
// something new to keep, and a box that is gone later has it here. An
// agent still at work is left alone.
func TestTUISavesTheConversationWhenATurnEnds(t *testing.T) {
	saved := make(chan string, 8)
	prev := saveConversationOf
	t.Cleanup(func() { saveConversationOf = prev })
	saveConversationOf = func(name string) { saved <- name }
	got := func() string {
		select {
		case name := <-saved:
			return name
		case <-time.After(2 * time.Second):
			return ""
		}
	}
	m := newTUI(nil)
	m.gotRuns([]boxrun.Run{{Box: "waits", Status: "blocked"}, {Box: "works", Status: "working"}})
	assert.Equal(t, "waits", got(), "seen waiting when the tui opens")

	m.gotRuns([]boxrun.Run{{Box: "waits", Status: "blocked"}, {Box: "works", Status: "idle"}})
	assert.Equal(t, "works", got(), "its turn ended")
	assert.Empty(t, saved, "waits said nothing new: not copied again")
}

// --conversation resumes what was saved, so it is refused with what
// starts something else, and where nothing was saved.
func TestCheckConversation(t *testing.T) {
	useOnctlHome(t)
	prev, prevPrompt, prevAgent := claudeConversation, claudePrompt, claudeAgent
	t.Cleanup(func() { claudeConversation, claudePrompt, claudeAgent = prev, prevPrompt, prevAgent })
	claudeAgent = boxrun.Claude

	claudeConversation = ""
	require.NoError(t, checkConversation())

	claudeConversation = conversationDir("r-old-1a2b")
	assert.ErrorContains(t, checkConversation(), "no conversation is saved")

	keepConversation(t, "r-old-1a2b", "11111111-aaaa")
	require.NoError(t, checkConversation())
	claudePrompt = "start over"
	assert.ErrorContains(t, checkConversation(), "--prompt")
	claudePrompt = ""
	claudeAgent = boxrun.OpenCode
	assert.ErrorContains(t, checkConversation(), "claude-code only")

	assert.Empty(t, conversationDir("../etc"), "a box's name is one path element")
}
