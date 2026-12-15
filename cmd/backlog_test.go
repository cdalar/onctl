package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/backlog"
	"github.com/cdalar/onctl/pkg/forge"
	boxrun "github.com/cdalar/onctl/pkg/run"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mergeForge is the pull requests' forge, recording what it merges.
type mergeForge struct{ merged []string }

func (f *mergeForge) PR(context.Context, string, int, string) (*forge.PR, error) { return nil, nil }
func (f *mergeForge) RerunFailed(context.Context, string, int64) error           { return nil }
func (f *mergeForge) UpdateBranch(context.Context, string, int, string) error    { return nil }
func (f *mergeForge) Merge(_ context.Context, repo string, n int, method, head string) error {
	f.merged = append(f.merged, fmt.Sprintf("%s#%d %s %s", repo, n, method, head))
	return nil
}

// stubBacklogHere makes this machine's backlog a file in a temporary
// directory, and its forge f; a project's is in a directory of its own
// beside it.
func stubBacklogHere(t *testing.T, f forge.Code) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "backlog.json")
	oldL, oldF := backlogLocalFor, backlogForge
	backlogLocalFor = func(project string) *backlog.Local {
		if project == "" {
			return &backlog.Local{Path: path, Command: "onctl"}
		}
		return &backlog.Local{Path: filepath.Join(dir, "projects", project, "backlog.json"), Command: "onctl", Project: project}
	}
	backlogForge = func(context.Context) (forge.Code, error) { return f, nil }
	t.Cleanup(func() { backlogLocalFor, backlogForge = oldL, oldF })
	for _, c := range append([]*cobra.Command{backlogCmd}, backlogCmd.Commands()...) {
		c.SetContext(t.Context())
	}
	return path
}

// stdout runs fn and returns what it printed.
func stdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	old := os.Stdout
	os.Stdout = w
	runErr := fn()
	os.Stdout = old
	require.NoError(t, w.Close())
	out, _ := io.ReadAll(r)
	return string(out), runErr
}

// An item added is listed; it's merged only once CI has passed on a head,
// at that head, and is done then.
func TestBacklogCommands(t *testing.T) {
	f := &mergeForge{}
	path := stubBacklogHere(t, f)
	backlogRepo = "o/r"
	t.Cleanup(func() { backlogRepo = "" })

	out, err := stdout(t, func() error { return backlogAddCmd.RunE(backlogAddCmd, []string{"fix", "the", "bug"}) })
	require.NoError(t, err)
	assert.Equal(t, "Queued #1 on o/r.\n", out)

	backlogOutput = "json"
	t.Cleanup(func() { backlogOutput = "tab" })
	out, err = stdout(t, func() error { return runBacklogLs(backlogLsCmd, nil) })
	require.NoError(t, err)
	var items []backlog.Item
	require.NoError(t, json.Unmarshal([]byte(out), &items))
	require.Len(t, items, 1)
	assert.Equal(t, "fix the bug", items[0].Goal)
	assert.Equal(t, backlog.Queued, items[0].State)

	assert.ErrorContains(t, backlogMergeCmd.RunE(backlogMergeCmd, []string{"1"}), "no pull request yet")
	require.NoError(t, backlog.Update(path, func(q *backlog.Backlog) error {
		it := q.Item(1)
		it.State, it.PR, it.ReadySHA = backlog.Active, 5, "abc"
		return nil
	}))
	_, err = stdout(t, func() error { return backlogMergeCmd.RunE(backlogMergeCmd, []string{"#1"}) })
	require.NoError(t, err)
	assert.Equal(t, []string{"o/r#5 squash abc"}, f.merged)
	q, _ := backlog.Load(path)
	assert.Equal(t, backlog.Done, q.Item(1).State)

	backlogOutput = "tab"
	out, err = stdout(t, func() error { return runBacklogLs(backlogLsCmd, nil) })
	require.NoError(t, err)
	assert.Empty(t, out, "a done item isn't listed without --all")

	assert.ErrorContains(t, backlogCancelCmd.RunE(backlogCancelCmd, []string{"1"}), "done already")
	assert.ErrorContains(t, backlogRetryCmd.RunE(backlogRetryCmd, []string{"x"}), "use an item's number")
}

// onctl backlog import --from carries another backlog file's open items
// in, once: a second import of the same file adds nothing, so no task is
// run twice. Without --from the command still moves the file's items to
// issues, which needs repositories named.
func TestBacklogImportFrom(t *testing.T) {
	stubBacklogHere(t, &mergeForge{})
	from := filepath.Join(t.TempDir(), "other.json")
	now := time.Now()
	require.NoError(t, backlog.Update(from, func(q *backlog.Backlog) error {
		q.Add("o/r", "fix the bug", "", 0, now)
		q.Add("o/r", "bump Go", "", 0, now)
		q.Add("o/r", "merged long ago", "", 0, now).State = backlog.Done
		return nil
	}))
	list := func() []backlog.Item {
		out, err := stdout(t, func() error { return runBacklogLs(backlogLsCmd, nil) })
		require.NoError(t, err)
		var items []backlog.Item
		require.NoError(t, json.Unmarshal([]byte(out), &items))
		return items
	}
	backlogOutput = "json"
	t.Cleanup(func() { backlogOutput, backlogFrom = "tab", "" })

	assert.ErrorContains(t, backlogImportCmd.RunE(backlogImportCmd, nil), "onctl backlog repos add",
		"without --from it moves the file's items to issues")
	assert.Empty(t, list())

	backlogFrom = from
	out, err := stdout(t, func() error { return backlogImportCmd.RunE(backlogImportCmd, nil) })
	require.NoError(t, err)
	assert.Equal(t, "Imported #1 on o/r.\nImported #2 on o/r.\n", out)
	assert.Len(t, list(), 2)

	out, err = stdout(t, func() error { return backlogImportCmd.RunE(backlogImportCmd, nil) })
	require.NoError(t, err)
	assert.Contains(t, out, "Nothing to import")
	assert.Len(t, list(), 2)

	backlogFrom = filepath.Join(t.TempDir(), "nope.json")
	assert.ErrorContains(t, backlogImportCmd.RunE(backlogImportCmd, nil), backlogFrom)
}

// A run goes on without you, so dispatch refuses to start without the
// credentials it can't ask for -- before it runs a pass -- and only on
// boxes, whose run status is how a pass sees a run end.
func TestBacklogDispatchNeeds(t *testing.T) {
	stubBacklogHere(t, &mergeForge{})
	err := runBacklogDispatch(backlogDispatchCmd, nil)
	assert.ErrorContains(t, err, "go on boxes")

	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	if _, err := backlogLauncher(backlogLocal()); err != nil {
		assert.Contains(t, err.Error(), "onctl claude login")
	} else {
		t.Skip("a Claude token is saved in this machine's Keychain")
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "tok")
	t.Setenv("ONCTL_GITHUB_TOKEN", "")
	if _, err := backlogLauncher(backlogLocal()); err != nil {
		assert.Contains(t, err.Error(), "ONCTL_GITHUB_TOKEN")
	}
	t.Setenv("ONCTL_GITHUB_TOKEN", "gh-tok")
	_, err = backlogLauncher(backlogLocal())
	assert.NoError(t, err)
}

// The backlog is a file or a forge's issues: its commands need no
// provider, so no login -- all but dispatch, which starts runs on boxes.
func TestBacklogCommandsNeedNoProvider(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ONCTL_CLOUD", "")
	t.Chdir(t.TempDir())
	for _, c := range append([]*cobra.Command{backlogCmd}, backlogCmd.Commands()...) {
		if c == backlogDispatchCmd {
			continue
		}
		assert.NoError(t, rootCmd.PersistentPreRunE(c, nil), c.Name())
	}
	assert.True(t, isBacklogCommand(backlogDispatchCmd))
	assert.False(t, isBacklogCommand(claudeCmd))
}

// firstLine feeds one-line listings: a multi-line description must not
// break the table, and surrounding blank space must not hide the text.
func TestFirstLine(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"empty", "", ""},
		{"single line", "fix the bug", "fix the bug"},
		{"multi line", "fix the bug\nmore detail", "fix the bug"},
		{"leading blank lines skipped", "\n\n  fix it\nrest", "fix it"},
		{"trailing newline", "fix it\n", "fix it"},
		{"only whitespace", " \n\t\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, firstLine(tt.in))
		})
	}
}

// cut bounds a column's width in runes, not bytes, and says when it cut.
func TestCut(t *testing.T) {
	tests := []struct {
		name string
		in   string
		n    int
		want string
	}{
		{"shorter than limit", "abc", 5, "abc"},
		{"exactly the limit", "abcde", 5, "abcde"},
		{"over the limit", "abcdef", 5, "abcd…"},
		{"empty", "", 3, ""},
		{"multibyte within limit", "héllo", 5, "héllo"},
		{"multibyte cut by runes", "héllo wörld", 5, "héll…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cut(tt.in, tt.n)
			assert.Equal(t, tt.want, got)
			assert.LessOrEqual(t, len([]rune(got)), tt.n)
		})
	}
}

// A backlog run goes on with nobody watching, so it gets pr-only's
// rules unless its item names another harness; none is how an item says
// it wants no rules at all.
func TestBacklogRunGetsItsHarness(t *testing.T) {
	withHarnessRepo(t)
	oldGoMod := repoHasGoMod
	repoHasGoMod = func(context.Context, string) bool { return false }
	t.Cleanup(func() { repoHasGoMod = oldGoMod })
	a := backlog.Action{Kind: backlog.Launch, Item: 3, Repo: "acme/web", Box: "web-fix-1a2b", Run: backlog.Code, Goal: "fix the login bug"}

	var log bytes.Buffer
	o, task, err := backlogRun(t.Context(), backlogLocal(), a, "CLAUDE_CODE_OAUTH_TOKEN=x", "", "gh-tok", &log)
	require.NoError(t, err)
	assert.NotNil(t, o.Configure)
	assert.Contains(t, log.String(), "An unattended run gets the pr-only (o/h@main 0123456) harness")
	assert.Equal(t, "web-fix-1a2b", o.Box)
	assert.Equal(t, "3", o.Spec.Labels[boxrun.LabelBacklog])
	assert.Contains(t, task.Prompt, "fix the login bug")

	log.Reset()
	a.Harness = "none"
	o, _, err = backlogRun(t.Context(), backlogLocal(), a, "CLAUDE_CODE_OAUTH_TOKEN=x", "", "gh-tok", &log)
	require.NoError(t, err)
	assert.Nil(t, o.Configure)
	assert.NotContains(t, log.String(), "harness")

	a.Harness = "docs"
	o, _, err = backlogRun(t.Context(), backlogLocal(), a, "CLAUDE_CODE_OAUTH_TOKEN=x", "", "gh-tok", &log)
	require.NoError(t, err)
	assert.NotNil(t, o.Configure)
	assert.NotContains(t, log.String(), "pr-only", "a harness with rules of its own stands in for pr-only")

	a.Harness = "nope"
	_, _, err = backlogRun(t.Context(), backlogLocal(), a, "CLAUDE_CODE_OAUTH_TOKEN=x", "", "gh-tok", &log)
	assert.ErrorContains(t, err, "--harness nope")
}

// onctl backlog add --harness is kept on the item, for its runs.
func TestBacklogAddKeepsTheHarness(t *testing.T) {
	stubBacklogHere(t, &mergeForge{})
	backlogRepo, backlogHarness = "o/r", "none"
	t.Cleanup(func() { backlogRepo, backlogHarness = "", "" })
	_, err := stdout(t, func() error { return backlogAddCmd.RunE(backlogAddCmd, []string{"fix", "the", "bug"}) })
	require.NoError(t, err)
	q, err := backlogLocal().Load(t.Context())
	require.NoError(t, err)
	require.NotNil(t, q.Item(1))
	assert.Equal(t, "none", q.Item(1).Harness)
	assert.NotNil(t, backlogAddCmd.Flags().Lookup("harness"))
}
