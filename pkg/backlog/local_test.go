package backlog

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/cdalar/onctl/pkg/forge"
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

// A project's backlog is its ledger for good: neither a ledger nor
// repositories set by hand move it elsewhere.
func TestLocalProject(t *testing.T) {
	l := &Local{Path: filepath.Join(t.TempDir(), "backlog.json"), Command: "onctl", Project: "acme/shop-project"}
	got, err := l.Ledger()
	if err != nil || got != "acme/shop-project" {
		t.Fatalf("Ledger() = %q, %v", got, err)
	}
	if err := l.SetLedger("acme/other-project"); err == nil {
		t.Error("SetLedger moved a project's backlog")
	}
	if err := l.SetRepos([]string{"acme/web"}); err == nil {
		t.Error("SetRepos moved a project's backlog")
	}
}
