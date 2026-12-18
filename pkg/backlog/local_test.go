package backlog

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/cdalar/onctl/pkg/forge"
	"github.com/cdalar/onctl/pkg/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// local is a Local in a temporary directory whose forge is f.
func local(t *testing.T, f *memForge) *Local {
	t.Helper()
	return &Local{Path: filepath.Join(t.TempDir(), "backlog.json"), Command: "onctl",
		Tasks: func(context.Context) (forge.Tasks, error) { return f, nil }}
}

// Until a repository is named the backlog is the file, and the forge
// isn't asked anything. Named, it's that repository's issues: an item
// added opens one, and one for a repository not named is refused, since
// its issue would never be read. Import moves the file's items over.
func TestLocalIsTheFileThenTheIssues(t *testing.T) {
	ctx := context.Background()
	f := newMemForge()
	l := local(t, f)

	_, err := l.Add(ctx, "o/r", "in the file", "", "", 0)
	require.NoError(t, err)
	assert.Empty(t, f.calls, "the forge is asked with no repositories named")
	s, err := l.Store(ctx)
	require.NoError(t, err)
	assert.Equal(t, File(l.Path), s)
	_, err = l.Import(ctx)
	assert.ErrorContains(t, err, "onctl backlog repos add")

	require.NoError(t, l.SetRepos([]string{"o/r"}))
	repos, err := l.Repos()
	require.NoError(t, err)
	assert.Equal(t, []string{"o/r"}, repos)
	it, err := l.Add(ctx, "o/r", "fix the bug", "opus", "none", 2)
	require.NoError(t, err)
	require.NotEmpty(t, f.calls)
	assert.Equal(t, "new o/r onctl,onctl:queued,onctl:p2", f.calls[0], "adding opens an issue")
	_, err = l.Add(ctx, "o/elsewhere", "g", "", "", 0)
	assert.ErrorContains(t, err, "onctl backlog repos add o/elsewhere first")

	q, err := l.Load(ctx)
	require.NoError(t, err)
	got := q.Item(it.ID)
	require.NotNil(t, got)
	assert.Equal(t, "fix the bug", got.Goal)
	assert.Equal(t, "none", got.Harness)
	assert.Len(t, q.Items, 1, "the file's item isn't the issues' until it's imported")

	opened, err := l.Import(ctx)
	require.NoError(t, err)
	assert.Equal(t, []string{"o/r#2"}, opened)
	file, err := Load(l.Path)
	require.NoError(t, err)
	assert.Equal(t, Cancelled, file.Item(1).State)

	// None named: the file again.
	require.NoError(t, l.SetRepos(nil))
	s, err = l.Store(ctx)
	require.NoError(t, err)
	assert.Equal(t, File(l.Path), s)
}

// What the backlog commands do to an item.
func TestLocalItemCommands(t *testing.T) {
	ctx := context.Background()
	l := local(t, newMemForge())
	it, err := l.Add(ctx, "o/r", "g", "", "", 0)
	require.NoError(t, err)

	assert.ErrorContains(t, l.Retry(ctx, it.ID), "not waiting for you", "only an item that needs you is retried")
	require.NoError(t, l.Change(ctx, it.ID, func(it *Item) error { it.State = NeedsYou; it.Reruns = []string{"abc"}; return nil }))
	require.NoError(t, l.Retry(ctx, it.ID))
	q, _ := l.Load(ctx)
	got := q.Item(it.ID)
	assert.Equal(t, Active, got.State)
	assert.Equal(t, DefaultBudget+1, got.Budget(), "a retry is one more run of each kind")
	assert.Empty(t, got.Reruns, "a failure seen before counts as new")

	require.NoError(t, l.Cancel(ctx, it.ID))
	assert.ErrorContains(t, l.Cancel(ctx, it.ID), "cancelled already")
	require.NoError(t, l.Merged(ctx, it.ID))
	q, _ = l.Load(ctx)
	assert.Equal(t, Cancelled, q.Item(it.ID).State, "a cancelled item stays cancelled")

	it, _ = l.Add(ctx, "o/r", "h", "", "", 0)
	require.NoError(t, l.Change(ctx, it.ID, func(it *Item) error { it.State, it.ReadySHA = Active, "abc"; return nil }))
	require.NoError(t, l.Merged(ctx, it.ID))
	q, _ = l.Load(ctx)
	assert.Equal(t, Done, q.Item(it.ID).State)
	assert.Empty(t, q.Item(it.ID).ReadySHA)
	assert.ErrorContains(t, l.Change(ctx, 99, func(*Item) error { return nil }), "no backlog item #99")

	one, three := 1, 3
	lim, err := l.SetLimits(ctx, &three, nil)
	require.NoError(t, err)
	assert.Equal(t, Limits{Global: 3, PerRepo: DefaultLimits.PerRepo}, lim)
	zero := 0
	_, err = l.SetLimits(ctx, nil, &zero)
	assert.ErrorContains(t, err, "at least 1")
	lim, err = l.SetLimits(ctx, nil, &one)
	require.NoError(t, err)
	assert.Equal(t, Limits{Global: 3, PerRepo: 1}, lim)
}

// A project's backlog never moves to repositories' issues or another
// ledger by hand. Its tasks are kept in the file unless this machine
// listed them from its issues before (their index is here): a project
// made before the file could hold them keeps them where they are.
func TestLocalProject(t *testing.T) {
	l := &Local{Path: filepath.Join(t.TempDir(), "backlog.json"), Command: "onctl", Project: "acme/shop-project"}
	where, err := l.KeptIn()
	require.NoError(t, err)
	assert.Equal(t, InFile, where, "a new project's tasks stay off the forge")
	ledger, err := l.Ledger()
	require.NoError(t, err)
	assert.Empty(t, ledger)
	s, err := l.Store(context.Background())
	require.NoError(t, err)
	assert.Equal(t, File(l.Path), s)

	require.NoError(t, os.WriteFile(l.Path+".index", []byte("{}"), 0o600))
	where, _ = l.KeptIn()
	assert.Equal(t, InIssues, where, "listed from its issues before: still there")
	ledger, _ = l.Ledger()
	assert.Equal(t, "acme/shop-project", ledger)

	require.NoError(t, l.SetKeptIn(InFile))
	where, _ = l.KeptIn()
	assert.Equal(t, InFile, where, "said: the index no longer decides")
	assert.Error(t, l.SetKeptIn("work items"))
	assert.Error(t, l.SetLedger("acme/other-project"), "SetLedger moved a project's backlog")
	assert.Error(t, l.SetRepos([]string{"acme/web"}), "SetRepos moved a project's backlog")
	_, err = (&Local{Path: l.Path}).KeptIn()
	assert.Error(t, err, "this machine's own backlog has repos and ledger instead")
}

// In the file, a task on a repository the project's project.yaml doesn't
// list is refused, as its issue would be on the ledger; and nothing is
// asked of the forge's issues.
func TestLocalProjectFileChecksRepos(t *testing.T) {
	ctx := context.Background()
	f := newMemForge()
	l := local(t, f)
	l.Project = "acme/shop-project"
	l.ReadProject = func(context.Context) (*project.Project, error) {
		return project.Parse([]byte(ledgerProject))
	}
	it, err := l.Add(ctx, "acme/web", "fix the bug", "", "", 0)
	require.NoError(t, err)
	assert.Equal(t, 1, it.ID)
	_, err = l.Add(ctx, "acme/elsewhere", "g", "", "", 0)
	assert.ErrorContains(t, err, "isn't a repository of the project shop")
	q, err := l.Load(ctx)
	require.NoError(t, err)
	assert.Len(t, q.Items, 1, "the refused task isn't kept")
	assert.Empty(t, f.calls, "the forge's issues are neither read nor written")
}

// Moving a project's tasks out of its issues copies the open ones into
// the file under the numbers they had, with their runs, and keeps them
// there; the issues are only read -- they stay open, unchanged.
func TestLocalMoveToFile(t *testing.T) {
	ctx := context.Background()
	f := &fileTasks{memForge: newMemForge(), files: map[string]string{"acme/shop-project:project.yaml": ledgerProject}}
	l := &Local{Path: filepath.Join(t.TempDir(), "backlog.json"), Command: "onctl", Project: "acme/shop-project",
		Tasks: func(context.Context) (forge.Tasks, error) { return f, nil }}
	f.addIssue("acme/shop-project", forge.Issue{Title: "fix the bug", Labels: []string{Label, "onctl:queued", RepoLabel + "web"}})
	f.addIssue("acme/shop-project", forge.Issue{Title: "add a page", Labels: []string{Label, "onctl:needs-you", RepoLabel + "api"}})
	require.NoError(t, l.SetKeptIn(InIssues))
	before, err := l.Load(ctx)
	require.NoError(t, err)
	require.Len(t, before.Items, 2)
	f.calls = nil

	moved, err := l.MoveToFile(ctx)
	require.NoError(t, err)
	require.Len(t, moved, 2)
	assert.Empty(t, f.calls, "nothing written to the forge")
	where, _ := l.KeptIn()
	assert.Equal(t, InFile, where)
	q, err := l.Load(ctx)
	require.NoError(t, err)
	require.Len(t, q.Items, 2)
	for _, it := range before.Items {
		got := q.Item(it.ID)
		require.NotNil(t, got, "#%d keeps its number", it.ID)
		assert.Equal(t, it.Goal, got.Goal)
		assert.Equal(t, it.State, got.State)
		assert.Equal(t, it.Repo, got.Repo)
		assert.NotEmpty(t, got.Repo)
	}
	added, err := l.Add(ctx, "acme/web", "next", "", "", 0) // no ReadProject here: not checked
	require.NoError(t, err)
	assert.Greater(t, added.ID, 2, "new numbers follow the moved ones")

	again, err := l.MoveToFile(ctx)
	require.NoError(t, err)
	assert.Empty(t, again, "in the file already: nothing to move")
}
