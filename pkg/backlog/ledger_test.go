package backlog

import (
	"context"
	"fmt"
	"io/fs"
	"testing"

	"github.com/cdalar/onctl/pkg/forge"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A run can open pull requests in more than one repository -- its
// project's notes are cloned beside the code -- and the backlog merges
// the item's pull request. Only a pull request of the item's own
// repository may become it, or a notes pull request (or another
// repository's #5) would be merged unreviewed.
func TestPRNumberIsTheItemsRepositorysOnly(t *testing.T) {
	assert.Equal(t, 5, prNumber("https://github.com/acme/web/pull/5", "acme/web"))
	assert.Equal(t, 5, prNumber("https://github.com/Acme/Web/pull/5", "acme/web"), "GitHub ignores case")
	assert.Zero(t, prNumber("https://github.com/acme/overlay-web/pull/5", "acme/web"), "the notes pull request")
	assert.Zero(t, prNumber("https://github.com/acme/web-docs/pull/5", "acme/web"), "a repository whose name starts the same")
	assert.Zero(t, prNumber("https://github.com/acme/web/pull/5", ""))
}

// A run whose box reports only its notes pull request leaves the item
// without one: the item's pull request is never the notes'.
func TestNotesPRIsNotTheItems(t *testing.T) {
	q := newQ(1)
	Decide(q, Obs{Now: t0, Boxes: map[string]Box{}})
	it := q.Items[0]
	boxes := map[string]Box{"q1-code-1": {State: "running", Status: "done", PRURL: "https://github.com/o/overlay/pull/9"}}
	Decide(q, Obs{Now: t0.Add(5 * 60e9), Boxes: boxes})
	assert.Zero(t, it.PR)
}

// A ledger issue with no repository to run on is never launched: it
// waits, saying what to do.
func TestItemWithoutRepoWaits(t *testing.T) {
	q := newQ(1)
	q.Items[0].Repo = ""
	acts := Decide(q, Obs{Now: t0, Boxes: map[string]Box{}})
	assert.Empty(t, acts)
	assert.Equal(t, Queued, q.Items[0].State)
	assert.Contains(t, q.Items[0].Note, "repo:<name>")
}

// fileTasks is memForge that also serves files, as GitHub does.
type fileTasks struct {
	*memForge
	files map[string]string
}

func (f *fileTasks) File(_ context.Context, repo, path string) ([]byte, error) {
	c, ok := f.files[repo+":"+path]
	if !ok {
		return nil, fmt.Errorf("%s: %w", path, fs.ErrNotExist)
	}
	return []byte(c), nil
}

var _ forge.Tasks = (*fileTasks)(nil)

// addIssue files an issue in repo as a person would, by hand.
func (f *fileTasks) addIssue(repo string, is forge.Issue) {
	is.Number = len(f.issues[repo]) + 1
	f.issues[repo] = append(f.issues[repo], &is)
}

const ledgerProject = `version: 1
name: shop
repos:
  - {name: web, url: https://github.com/acme/web}
  - {name: api, url: https://github.com/acme/api.git}
`

func ledgerLocal(t *testing.T) (*Local, *fileTasks) {
	t.Helper()
	f := &fileTasks{memForge: newMemForge(), files: map[string]string{"acme/shop:project.yaml": ledgerProject}}
	l := &Local{Path: t.TempDir() + "/backlog.json", Command: "onctl",
		Tasks: func(context.Context) (forge.Tasks, error) { return f, nil }}
	require.NoError(t, l.SetLedger("acme/shop"))
	return l, f
}

// On a ledger the backlog is the project's: an item's issue opens in the
// project's repository, whichever repository the task is on, labelled
// with that repository's name in project.yaml, and reads back as a task
// on it -- so a person can file one by hand with the same label.
func TestLedgerKeepsIssuesInTheProjectRepo(t *testing.T) {
	ctx := context.Background()
	l, f := ledgerLocal(t)
	it, err := l.Add(ctx, "acme/api", "add rate limiting to the API", "", "", 0)
	require.NoError(t, err)
	assert.Equal(t, "acme/api", it.Repo)

	require.Len(t, f.issues["acme/shop"], 1, "opened in the ledger")
	assert.Empty(t, f.issues["acme/api"], "nothing opened in the task's repository")
	is := f.issues["acme/shop"][0]
	assert.Contains(t, is.Labels, "repo:api")
	assert.Contains(t, is.Labels, "onctl:queued")

	// By hand, in the ledger: a task on web.
	f.addIssue("acme/shop", forge.Issue{Title: "fix the checkout button", Labels: []string{Label, "repo:web"}})
	// And one nobody said the repository of.
	f.addIssue("acme/shop", forge.Issue{Title: "something somewhere", Labels: []string{Label}})
	q, err := l.Load(ctx)
	require.NoError(t, err)
	require.Len(t, q.Items, 3)
	byGoal := map[string]string{}
	for _, it := range q.Items {
		byGoal[it.Goal] = it.Repo
	}
	assert.Equal(t, "acme/api", byGoal["add rate limiting to the API"])
	assert.Equal(t, "acme/web", byGoal["fix the checkout button"])
	assert.Equal(t, "", byGoal["something somewhere"])

	// What's written later goes to the ledger's issue too, never to the
	// task's repository.
	require.NoError(t, l.Change(ctx, it.ID, func(it *Item) error { it.Note = "looked at"; return nil }))
	for _, c := range f.calls {
		assert.NotContains(t, c, "acme/api", "a write went to the task's repository")
	}
	assert.Contains(t, f.calls, "comment acme/shop#1 onctl: queued: looked at")
}

// A repository the project doesn't list has no notes and no label to
// name it by: adding a task on it is refused, opening nothing.
func TestLedgerRefusesRepoOutsideProject(t *testing.T) {
	l, f := ledgerLocal(t)
	_, err := l.Add(context.Background(), "acme/other", "do a thing there", "", "", 0)
	assert.ErrorContains(t, err, "isn't a repository of the project shop")
	assert.Empty(t, f.issues["acme/shop"])
}

// A ledger and repositories' issues at once would split the backlog in
// two: refused until one goes.
func TestLedgerAndReposConflict(t *testing.T) {
	l, _ := ledgerLocal(t)
	require.NoError(t, l.SetRepos([]string{"acme/web"}))
	_, err := l.Load(context.Background())
	assert.ErrorContains(t, err, "both a ledger")
	require.NoError(t, l.SetLedger(""))
	_, err = l.Load(context.Background())
	assert.NoError(t, err)
}

// Without its project.yaml a ledger can't tell which repository a task
// is on: it is an error, not a backlog of tasks on nothing.
func TestLedgerNeedsProjectYAML(t *testing.T) {
	l, f := ledgerLocal(t)
	delete(f.files, "acme/shop:project.yaml")
	_, err := l.Load(context.Background())
	assert.ErrorContains(t, err, "project.yaml")
}
