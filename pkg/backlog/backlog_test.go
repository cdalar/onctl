package backlog

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/forge"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// otherBacklog writes a backlog file kept elsewhere, as fn fills it, and
// returns its path.
func otherBacklog(t *testing.T, fn func(q *Backlog)) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "other.json")
	require.NoError(t, Update(path, func(q *Backlog) error { fn(q); return nil }))
	return path
}

// Another backlog's open items are carried in once: the finished ones
// stay behind, and importing the same file again adds nothing, so a
// second import never runs a task twice.
func TestImportFromCarriesOpenItemsOnce(t *testing.T) {
	ctx, now := context.Background(), time.Now()
	from := otherBacklog(t, func(q *Backlog) {
		q.Add("o/r", "fix the bug", "", 0, now)
		q.Add("o/r", "bump Go", "", 0, now).State = NeedsYou
		q.Add("o/r", "merged long ago", "", 0, now).State = Done
		q.Add("o/r", "called off", "", 0, now).State = Cancelled
	})
	l := local(t, newMemForge())

	added, err := l.ImportFrom(ctx, from)
	require.NoError(t, err)
	require.Len(t, added, 2)
	q, err := l.Load(ctx)
	require.NoError(t, err)
	require.Len(t, q.Items, 2)
	assert.Equal(t, "fix the bug", q.Items[0].Goal)
	assert.Equal(t, NeedsYou, q.Items[1].State)

	added, err = l.ImportFrom(ctx, from)
	require.NoError(t, err)
	assert.Empty(t, added, "items already imported are recognised by repository and task")
	q, err = l.Load(ctx)
	require.NoError(t, err)
	assert.Len(t, q.Items, 2)
}

// An imported item gets an ID of the backlog it joins: the other file's
// own numbering would clash with the items already here, and commands
// name items by ID. What its runs are started with comes along.
func TestImportFromGivesNewIDsAndKeepsSettings(t *testing.T) {
	ctx, now := context.Background(), time.Now()
	from := otherBacklog(t, func(q *Backlog) {
		it := q.Add("o/r", "theirs", "opus", 3, now)
		it.Harness = "review"
	})
	l := local(t, newMemForge())
	mine, err := l.Add(ctx, "o/r", "mine", "", "", 0)
	require.NoError(t, err)
	require.Equal(t, 1, mine.ID)

	added, err := l.ImportFrom(ctx, from)
	require.NoError(t, err)
	require.Len(t, added, 1)
	assert.Equal(t, 2, added[0].ID)
	q, err := l.Load(ctx)
	require.NoError(t, err)
	assert.Equal(t, "mine", q.Item(1).Goal)
	got := q.Item(2)
	require.NotNil(t, got)
	assert.Equal(t, "theirs", got.Goal)
	assert.Equal(t, 3, got.Priority)
	assert.Equal(t, "opus", got.Model)
	assert.Equal(t, "review", got.Harness)
	next, err := l.Add(ctx, "o/r", "after", "", "", 0)
	require.NoError(t, err)
	assert.Equal(t, 3, next.ID)
}

// An item whose pull request is being watched carries on where it was:
// it arrives active with its pull request and run, and the next pass
// watches that pull request instead of starting the task again.
func TestImportFromKeepsAnActiveItemGoing(t *testing.T) {
	ctx, now := context.Background(), time.Now()
	ended := now.Add(-time.Hour)
	from := otherBacklog(t, func(q *Backlog) {
		it := q.Add("o/r", "fix the bug", "", 0, now)
		it.State, it.Branch, it.PR, it.Extra = Active, "fix-bug", 7, 1
		it.Runs = []Run{{Kind: Code, Box: "q9-code-1", Started: ended.Add(-time.Hour), Launched: true, Ended: &ended, Outcome: OutcomeDone}}
	})
	l := local(t, newMemForge())

	_, err := l.ImportFrom(ctx, from)
	require.NoError(t, err)
	q, err := l.Load(ctx)
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	it := q.Items[0]
	assert.Equal(t, Active, it.State)
	assert.Equal(t, 7, it.PR)
	assert.Equal(t, "fix-bug", it.Branch)
	assert.Equal(t, 1, it.Extra)
	require.Len(t, it.Runs, 1)
	assert.Equal(t, "q9-code-1", it.Runs[0].Box)

	var launched []Action
	code := &fakeCode{pr: &forge.PR{State: "OPEN", Mergeable: "MERGEABLE", Head: "abc123", Base: "main", Checks: "pending"}}
	d := &Dispatcher{Store: l, Path: l.Path, Boxes: &fakeBoxes{}, Owner: "here",
		Forge:  func(context.Context) (forge.Code, error) { return code, nil },
		Launch: func(_ context.Context, a Action) error { launched = append(launched, a); return nil }}
	_, err = d.Pass(ctx)
	require.NoError(t, err)
	d.wg.Wait()
	assert.Empty(t, launched, "no new run for an item that has its pull request")
	assert.Contains(t, code.seen(), "pr o/r#7 fix-bug", "its pull request is what the pass looks at")
	q, err = l.Load(ctx)
	require.NoError(t, err)
	assert.Len(t, q.Items[0].Runs, 1)
}

// A file that isn't there is an error naming it, rather than an empty
// backlog with nothing to import; one a newer format wrote is refused,
// since fields this version doesn't know would be dropped on the way in.
func TestImportFromRefusesWhatItCannotRead(t *testing.T) {
	ctx := context.Background()
	l := local(t, newMemForge())

	missing := filepath.Join(t.TempDir(), "nope.json")
	_, err := l.ImportFrom(ctx, missing)
	assert.ErrorContains(t, err, missing)

	newer := filepath.Join(t.TempDir(), "newer.json")
	data := `{"version":` + strconv.Itoa(Version+1) + `,"next":1,"items":[{"id":1,"repo":"o/r","goal":"g","state":"queued"}]}`
	require.NoError(t, os.WriteFile(newer, []byte(data), 0o600))
	_, err = l.ImportFrom(ctx, newer)
	assert.ErrorIs(t, err, ErrNewer)

	q, err := l.Load(ctx)
	require.NoError(t, err)
	assert.Empty(t, q.Items)
}

// While the backlog is repositories' issues, an item of a repository not
// named would open an issue that's never read, and again on every import:
// the import is refused before anything is opened.
func TestImportFromRefusesAnUnnamedRepository(t *testing.T) {
	ctx, now := context.Background(), time.Now()
	from := otherBacklog(t, func(q *Backlog) {
		q.Add("o/r", "here", "", 0, now)
		q.Add("o/elsewhere", "not here", "", 0, now)
	})
	f := newMemForge()
	l := local(t, f)
	require.NoError(t, l.SetRepos([]string{"o/r"}))

	_, err := l.ImportFrom(ctx, from)
	assert.ErrorContains(t, err, "onctl backlog repos add o/elsewhere first")
	assert.Empty(t, f.calls, "nothing is opened")
}
