package backlog

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/cdalar/onctl/pkg/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// local is a Local in a temporary directory.
func local(t *testing.T) *Local {
	t.Helper()
	return &Local{Path: filepath.Join(t.TempDir(), "backlog.json"), Command: "onctl"}
}

// The backlog is its file, and only that: what is added is there, with
// what it was added with, for the next process to read.
func TestLocalIsItsFile(t *testing.T) {
	ctx := context.Background()
	l := local(t)
	it, err := l.Add(ctx, "o/r", "fix the bug", "opus", "none", 2)
	require.NoError(t, err)
	q, err := Load(l.Path)
	require.NoError(t, err)
	got := q.Item(it.ID)
	require.NotNil(t, got)
	assert.Equal(t, "fix the bug", got.Goal)
	assert.Equal(t, "none", got.Harness)
	assert.Equal(t, 2, got.Priority)
}

// What the backlog commands do to an item.
func TestLocalItemCommands(t *testing.T) {
	ctx := context.Background()
	l := local(t)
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

// A task on a repository the project's project.yaml doesn't list is
// refused: no run could clone it as part of the project.
func TestLocalProjectFileChecksRepos(t *testing.T) {
	ctx := context.Background()
	l := local(t)
	l.Project = "acme/shop-project"
	l.ReadProject = func(context.Context) (*project.Project, error) {
		return project.Parse([]byte(shopProject))
	}
	it, err := l.Add(ctx, "acme/web", "fix the bug", "", "", 0)
	require.NoError(t, err)
	assert.Equal(t, 1, it.ID)
	_, err = l.Add(ctx, "acme/elsewhere", "g", "", "", 0)
	assert.ErrorContains(t, err, "isn't a repository of the project shop")
	q, err := l.Load(ctx)
	require.NoError(t, err)
	assert.Len(t, q.Items, 1, "the refused task isn't kept")
}

const shopProject = `version: 1
name: shop
repos:
  - {name: web, url: https://github.com/acme/web}
  - {name: api, url: https://github.com/acme/api.git}
`
