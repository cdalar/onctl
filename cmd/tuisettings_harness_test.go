package cmd

import (
	"testing"

	"github.com/cdalar/onctl/pkg/board"
	"github.com/cdalar/onctl/pkg/harness"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// enter on Settings' Harness opens a pick of the harnesses -- yours, then
// the harness repository's, as `onctl harness ls` lists them -- so a
// name needn't be known or typed: enter on one saves it and goes back to
// Settings. The pick also has the default, none, and a name or directory
// typed in; the one in use is marked.
func TestTUISettingsHarnessPick(t *testing.T) {
	withHarnessRepo(t)
	withAgentConfig(t)
	yourHarness(t, "docs-only", "CLAUDE.md", "# Only the docs")
	m := listed(t, tuiFixture(), 160, 40)
	_ = m.openView(settingsView)
	m.top().selected = "harness"
	m, cmd := press(t, m, "enter")
	require.Equal(t, harnessPickView, m.top().view)
	m = deliver(t, m, cmd)
	assert.Equal(t, harnessPickDefault+" "+harnessPickNone+" "+harnessPickOther+" docs-only docs pr-only", keys(m.rows()), "yours first, then the repository's")
	assert.Equal(t, []string{"docs-only", "yours", "Only the docs", ""}, m.rows()[3].cells)
	assert.Equal(t, "*", m.rows()[0].cells[3], "nothing set: the default is the one in use")

	m.top().selected = "pr-only"
	m, _ = press(t, m, "enter")
	assert.Equal(t, "pr-only", agentFileSettings()["harness"])
	assert.Equal(t, settingsView, m.top().view, "picked: back on Settings")

	m.top().selected = "harness"
	m, cmd = press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Equal(t, "*", m.rows()[5].cells[3], "the one in use is marked")
	m.top().selected = harnessPickNone
	m, _ = press(t, m, "enter")
	assert.Equal(t, harness.None, agentFileSettings()["harness"], "none is a harness a run can be given: no harness, not the default")
	assert.Equal(t, settingsView, m.top().view)

	m.top().selected = "harness"
	m, cmd = press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Equal(t, "*", m.rows()[1].cells[3], "none is marked")
	m.top().selected = harnessPickOther
	m, _ = press(t, m, "enter")
	require.True(t, m.tasking, "other: its name is typed")
	for range harness.None {
		m, _ = press(t, m, "backspace")
	}
	for _, r := range "./rules" {
		m, _ = press(t, m, string(r))
	}
	m, _ = press(t, m, "enter")
	assert.Equal(t, "./rules", agentFileSettings()["harness"])
	assert.Equal(t, settingsView, m.top().view, "typed: back on Settings too")

	m.top().selected = "harness"
	m, cmd = press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Equal(t, []string{"other…", "", "./rules", "*"}, m.rows()[2].cells, "a directory is shown on the other row")
	m.top().selected = harnessPickDefault
	m, _ = press(t, m, "enter")
	assert.Equal(t, "", agentFileSettings()["harness"], "the default is no setting")
}

// Your own harnesses are listed even when the harness repository can't
// be reached, with the reason as the flash: being offline mustn't take
// the pick away.
func TestTUISettingsHarnessPickWithoutTheRepository(t *testing.T) {
	gh := withHarnessRepo(t)
	gh.down.Store(true)
	withAgentConfig(t)
	yourHarness(t, "docs-only", "CLAUDE.md", "# Only the docs")
	m := listed(t, tuiFixture(), 160, 40)
	_ = m.openView(settingsView)
	m.top().selected = "harness"
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Equal(t, harnessPickDefault+" "+harnessPickNone+" "+harnessPickOther+" docs-only", keys(m.rows()))
	assert.Contains(t, m.flash, "o/h@main")
}

// h on a todo task opens the same pick for that task alone: the default
// is Settings' Harness, and the row picked is written into the file as
// the task's own, which wins over Settings' when it starts.
func TestBoardRulesPick(t *testing.T) {
	withHarnessRepo(t)
	withAgentConfig(t)
	require.NoError(t, saveAgentSetting("harness", "pr-only"))
	path := seedBoard(t, &board.Task{ID: 1, Repo: "o/r", Task: "fix the flaky test", State: board.Todo})
	withRuns(t)
	m := openBoard(t)
	m, cmd := press(t, m, "h")
	require.Equal(t, harnessPickView, m.top().view)
	m = deliver(t, m, cmd)
	assert.Equal(t, []string{"default", "", "Settings' Harness: pr-only", "*"}, m.rows()[0].cells)
	assert.Equal(t, harnessPickDefault+" "+harnessPickNone+" "+harnessPickOther+" docs pr-only", keys(m.rows()))

	m.top().selected = "docs"
	m, cmd = press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Equal(t, boardView, m.top().view, "picked: back on the Board")
	assert.Equal(t, "docs", loadTasks(t, path)[0].Harness)
	assert.Equal(t, "docs", m.rows()[0].cells[6], "the Board says which harness a task has")
	assert.Equal(t, "pr-only", agentFileSettings()["harness"], "Settings keep theirs")

	m, cmd = press(t, m, "h")
	m = deliver(t, m, cmd)
	assert.Equal(t, "*", m.rows()[3].cells[3], "the task's own is marked")
	m.top().selected = harnessPickDefault
	m, cmd = press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Equal(t, "", loadTasks(t, path)[0].Harness, "default: Settings' again")
}
