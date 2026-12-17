package cmd

import (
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
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mergeForge is the pull requests' forge, recording what it merges.
// mergeForge records merges; its pull requests are prs, by number.
type mergeForge struct {
	merged   []string
	prs      map[int]*forge.PR
	branches map[string]int // PRForBranch's answers, by branch
}

func (f *mergeForge) PRForBranch(_ context.Context, _ string, branch string) (int, error) {
	return f.branches[branch], nil
}

func (f *mergeForge) PR(_ context.Context, _ string, n int, _ string) (*forge.PR, error) {
	return f.prs[n], nil
}
func (f *mergeForge) RerunFailed(context.Context, string, int64) error        { return nil }
func (f *mergeForge) UpdateBranch(context.Context, string, int, string) error { return nil }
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
	assert.ErrorContains(t, backlogCancelCmd.RunE(backlogCancelCmd, []string{"x"}), "use an item's number")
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

// The backlog is a file or a forge's issues: its commands need no
// provider, so no login. Dispatching left onctl: nothing here starts a
// run on its own.
func TestBacklogCommandsNeedNoProvider(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ONCTL_CLOUD", "")
	t.Chdir(t.TempDir())
	for _, c := range append([]*cobra.Command{backlogCmd}, backlogCmd.Commands()...) {
		assert.NoError(t, rootCmd.PersistentPreRunE(c, nil), c.Name())
	}
	for _, gone := range []string{"dispatch", "limit", "retry", "change"} {
		c, _, err := backlogCmd.Find([]string{gone})
		assert.True(t, err != nil || c == backlogCmd, "onctl backlog %s is still a command", gone)
	}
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
