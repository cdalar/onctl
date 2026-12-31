package cmd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/board"
	boxrun "github.com/cdalar/onctl/pkg/run"
	tea "github.com/charmbracelet/bubbletea"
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

// keepWork writes work as saved from box: r's bundle.
func keepWork(t *testing.T, box string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(workDir(box), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(workDir(box), "r.bundle"), []byte("# v2 git bundle\n"), 0o600))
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
		&board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky test", State: board.Active, Box: "r-old-1a2b"},
		&board.Task{ID: 2, Repo: "o/r", Task: "bump Go", State: board.Active, Box: "r-lost-3c4d"},
	)
	keepConversation(t, "r-old-1a2b", "11111111-aaaa")
	keepWork(t, "r-old-1a2b")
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
	assert.True(t, boxrun.HasWork(workDir(box)), "and so is the work kept with it")
	assert.False(t, boxrun.HasWork(workDir("r-old-1a2b")))

	// The new box's agent resumes it: no first message to start over
	// with, and the work put back on its clone.
	line := strings.Join(withWork(withConversation(sessionArgs("o/r", box, "fix the flaky test", ""), conversationDir(box), ""), box), " ")
	assert.Contains(t, line, "--conversation "+conversationDir(box))
	assert.Contains(t, line, "--work "+workDir(box))
	assert.NotContains(t, line, "--prompt")
	assert.Contains(t, line, "--harness", "it still works under the task's harness")
	assert.NotContains(t, strings.Join(withWork(nil, "r-none"), " "), "--work", "a box with no work kept gets no flag")
}

// A task moved to a new box under another harness was cut off in the
// middle of its agent's turn, and nobody is attached to say "go on": with
// no message its agent sits at an empty prompt and the task stops (it
// did, waiting for a pull request's checks that were never looked at
// again). So the move tells the agent to carry on, in place of the task
// said again from the start.
func TestMovedTaskIsToldToCarryOn(t *testing.T) {
	useOnctlHome(t)
	told := movedTaskPrompt("pr-merge", false)
	assert.Contains(t, told, "pr-merge", "which harness it works under now")
	assert.Contains(t, told, "carry on")
	assert.Contains(t, told, "so is what wasn't pushed", "nothing of its work came along")
	assert.Contains(t, movedTaskPrompt("", false), "Settings' harness")
	assert.Contains(t, movedTaskPrompt("", true), "put back on this box's clone", "its work came along: it isn't told it is lost")
	assert.NotContains(t, movedTaskPrompt("", true), "so is what wasn't pushed")

	args := withConversation(sessionArgs("o/r", "r-new-1a2b", "fix the flaky test", "pr-merge"), conversationDir("r-new-1a2b"), told)
	i := slices.Index(args, "--prompt")
	require.GreaterOrEqual(t, i, 0, "the agent is told something")
	assert.Equal(t, told, args[i+1])
	assert.Equal(t, 1, strings.Count(strings.Join(args, " "), "--prompt"))
	assert.NotContains(t, strings.Join(args, " "), "fix the flaky test", "not the task from the start")
	assert.Contains(t, args, "--conversation")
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
// starts something else, and where nothing was saved. A --prompt doesn't
// start something else: it is what the agent is told as it carries on.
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
	claudePrompt = "carry on"
	require.NoError(t, checkConversation())
	claudePrompt = ""
	prevContinue := claudeContinue
	t.Cleanup(func() { claudeContinue = prevContinue })
	claudeContinue = true
	assert.ErrorContains(t, checkConversation(), "--continue")
	claudeContinue = false
	claudeAgent = boxrun.OpenCode
	assert.ErrorContains(t, checkConversation(), "claude-code only")

	assert.Empty(t, conversationDir("../etc"), "a box's name is one path element")
	assert.Empty(t, workDir("../etc"))
}

// --work puts saved work back, so it is refused where nothing is saved.
func TestCheckWork(t *testing.T) {
	useOnctlHome(t)
	prev := claudeWork
	t.Cleanup(func() { claudeWork = prev })
	claudeWork = ""
	require.NoError(t, checkWork())
	claudeWork = workDir("r-old-1a2b")
	assert.ErrorContains(t, checkWork(), "no work is saved")
	keepWork(t, "r-old-1a2b")
	require.NoError(t, checkWork())
}

// A task box's work is saved from the task's clone on the box, which
// the Board knows from the task's repository; a box with no task has no
// clone the Board knows of, so nothing is looked for there.
func TestTaskRepoDirs(t *testing.T) {
	useOnctlHome(t)
	seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky test", State: board.Active, Box: "r-1a2b"})
	assert.Equal(t, []string{"/root/r"}, taskRepoDirs("r-1a2b"))
	assert.Nil(t, taskRepoDirs("stray"))
	assert.True(t, isTaskBox("r-1a2b"))
	assert.False(t, isTaskBox("stray"))
}

// harnessTyped presses h on the task under the cursor, types rules on the
// pick's other… row, and gives the model what looking at the task's box
// found.
func harnessTyped(t *testing.T, m tuiModel, rules string) tuiModel {
	t.Helper()
	m, _ = press(t, m, "h")
	require.Equal(t, harnessPickView, m.top().view)
	m.top().selected = harnessPickOther
	m, _ = press(t, m, "enter")
	require.True(t, m.tasking)
	m = typeIn(t, m, rules)
	m, cmd := press(t, m, "enter")
	for _, msg := range runCmd(cmd) {
		if check, ok := msg.(tuiHarnessCheckMsg); ok {
			next, _ := m.Update(check)
			m = next.(tuiModel)
		}
	}
	return m
}

// An agent starts under its harness, so a task that has started gets
// another by moving to a new box: its conversation is copied here, its
// box deleted and a new one made that carries on with the conversation
// under the new harness. Nothing is deleted before you are told what
// isn't pushed and would go with the box, and say yes.
func TestTUIBoardHarnessOnAStartedTaskMovesIt(t *testing.T) {
	useOnctlHome(t)
	withCloudProvider(t, "hetzner")
	reg := t.TempDir()
	prevReg, prevCheck, prevDestroy := boxrun.RegistryPath, checkTaskBox, beforeDestroy
	t.Cleanup(func() { boxrun.RegistryPath, checkTaskBox, beforeDestroy = prevReg, prevCheck, prevDestroy })
	boxrun.RegistryPath = func() (string, error) { return filepath.Join(reg, "agents.json"), nil }
	beforeDestroy = func(string) {}
	// Looking at the box copies its conversation and its work, and finds
	// a commit that isn't pushed.
	checkTaskBox = func(box, repo string) (string, error) {
		keepConversation(t, box, "11111111-aaaa")
		keepWork(t, box)
		return "/root/r: 1 commit(s) on fix not pushed", nil
	}
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky test", State: board.Active, Box: "web"})
	withRuns(t, boxrun.Run{Box: "web", Repo: "o/r", Status: "done"})
	m := openBoard(t)
	f := m.c.Provider().(*tuiFakeProvider)

	m = harnessTyped(t, m, "pr-merge")
	require.NotNil(t, m.dialog, "it asks before it deletes a box")
	assert.Equal(t, "Move #1 to a new box under pr-merge?", m.dialog.title)
	body := strings.Join(m.dialog.body, "\n")
	assert.Contains(t, body, "web is deleted")
	assert.Contains(t, body, "1 commit(s) on fix not pushed", "what is only on the box is said first")
	assert.Contains(t, body, "kept here, and put back on the new box", "and that it comes along")
	assert.NotContains(t, body, "lost with the box")
	assert.Empty(t, loadTasks(t, path)[0].Harness, "nothing changes until yes")
	assert.NotContains(t, f.calls, "destroy web")

	// No: the task is as it was.
	m, _ = press(t, m, "n")
	assert.Nil(t, m.dialog)
	assert.Equal(t, "web", loadTasks(t, path)[0].Box)
	assert.NotContains(t, f.calls, "destroy web")

	// Yes: the harness is the task's, the box goes, a new one carries on.
	m = harnessTyped(t, m, "pr-merge")
	m, cmd := press(t, m, "y")
	assert.Equal(t, "pr-merge", loadTasks(t, path)[0].Harness)
	var started tea.Cmd
	for _, msg := range runCmd(cmd) {
		if moved, ok := msg.(tuiHarnessMovedMsg); ok {
			next, c := m.Update(moved)
			m, started = next.(tuiModel), c
		}
	}
	assert.Contains(t, f.calls, "destroy web")
	require.NotNil(t, started, "onctl agent, on the new box")
	assert.False(t, m.flashErr, m.flash)
	box := loadTasks(t, path)[0].Box
	require.NotEqual(t, "web", box, "a new box")
	assert.Equal(t, "11111111-aaaa", savedConversation(box), "which carries on with the conversation")
	assert.True(t, boxrun.HasWork(workDir(box)), "and gets the work back")
}

// A task whose conversation can't be kept is not moved: a new box would
// start it over, which h doesn't say it does. Its box and its harness
// stay as they are.
func TestTUIBoardHarnessKeepsABoxItCantCarryOnFrom(t *testing.T) {
	useOnctlHome(t)
	withCloudProvider(t, "hetzner")
	prevCheck := checkTaskBox
	t.Cleanup(func() { checkTaskBox = prevCheck })
	checkTaskBox = func(box, repo string) (string, error) { return "", nil } // an OpenCode box: nothing to copy
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky test", State: board.Active, Box: "web"})
	withRuns(t, boxrun.Run{Box: "web", Repo: "o/r", Status: "done"})
	m := openBoard(t)

	m = harnessTyped(t, m, "pr-merge")
	require.NotNil(t, m.dialog)
	assert.True(t, m.dialog.alert, "an error to read, not a question")
	assert.Contains(t, m.flash, "conversation couldn't be kept")
	assert.Equal(t, board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky test", State: board.Active, Box: "web"}, *loadTasks(t, path)[0])
	assert.NotContains(t, m.c.Provider().(*tuiFakeProvider).calls, "destroy web")
}
