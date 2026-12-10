package backlog

import (
	"context"
	"fmt"
	"io/fs"
	"strings"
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
// without one: the item's pull request is never the notes'. Nor is the
// task run again, which would likely change only notes again (an e2e
// run did): it needs you, naming the notes pull request.
func TestNotesPRIsNotTheItems(t *testing.T) {
	q := newQ(1)
	Decide(q, Obs{Now: t0, Boxes: map[string]Box{}})
	it := q.Items[0]
	boxes := map[string]Box{"q1-code-1": {State: "running", Status: "done", PRURL: "https://github.com/o/overlay/pull/9",
		PRURLs: []string{"https://github.com/o/overlay/pull/9"}}}
	acts := Decide(q, Obs{Now: t0.Add(5 * 60e9), Boxes: boxes})
	assert.Zero(t, it.PR)
	assert.Equal(t, NeedsYou, it.State)
	assert.Contains(t, it.Note, "https://github.com/o/overlay/pull/9")
	for _, k := range kinds(acts) {
		assert.False(t, strings.HasPrefix(k, "launch"), "no second run: %s", k)
	}
}

// The item's pull request is found among all the box reported, wherever
// it is in the list: the first one isn't always the code's.
func TestItemsPRAmongSeveral(t *testing.T) {
	q := newQ(1)
	Decide(q, Obs{Now: t0, Boxes: map[string]Box{}})
	it := q.Items[0]
	boxes := map[string]Box{"q1-code-1": {State: "running", Status: "done", PRURL: "https://github.com/o/overlay/pull/9",
		PRURLs: []string{"https://github.com/o/overlay/pull/9", "https://github.com/o/ra/pull/42"}}}
	Decide(q, Obs{Now: t0.Add(5 * 60e9), Boxes: boxes})
	assert.Equal(t, 42, it.PR)
	assert.Equal(t, Active, it.State)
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

// blockedQ is a backlog of n queued items on o/r, as a ledger has them:
// item i's issue is #i.
func blockedQ(n int) *Backlog {
	q := &Backlog{Limits: Limits{Global: 10, PerRepo: 10}}
	for i := 0; i < n; i++ {
		q.Add("o/r", fmt.Sprintf("goal %d", i+1), "", 0, t0)
	}
	return q
}

func blockOn(it *Item, bs ...Blocker) { it.BlockedBy = bs }

func launched(acts []Action) []int {
	var ids []int
	for _, a := range acts {
		if a.Kind == Launch {
			ids = append(ids, a.Item)
		}
	}
	return ids
}

// A task waits until every task it's blocked by has had its pull
// request merged: being worked on, or having a pull request open, isn't
// enough -- its run would start from code that isn't on the base yet.
func TestBlockedItemWaitsForMerge(t *testing.T) {
	q := blockedQ(2)
	api, web := q.Items[0], q.Items[1]
	blockOn(web, Blocker{Issue: 1, ID: api.ID})

	acts := Decide(q, Obs{Now: t0, Boxes: map[string]Box{}})
	assert.Equal(t, []int{api.ID}, launched(acts), "only the blocker starts")
	assert.Equal(t, Queued, web.State)
	assert.Equal(t, "waiting for issue #1 to be merged", web.Note)

	api.PR, api.State = 5, Active
	api.Runs[0].Ended = &t0
	assert.NotContains(t, launched(Decide(q, Obs{Now: t0, Boxes: map[string]Box{}})), web.ID, "an open pull request isn't merged")

	api.State = Done
	assert.Contains(t, launched(Decide(q, Obs{Now: t0, Boxes: map[string]Box{}})), web.ID)
}

// A blocker that will never be merged must not leave the task queued
// forever without a word: it needs you, saying why.
func TestBlockerThatWillNeverBeDone(t *testing.T) {
	for name, c := range map[string]struct {
		blocker Blocker
		setup   func(q *Backlog)
		want    string
	}{
		"cancelled in the backlog": {Blocker{Issue: 1, ID: 1}, func(q *Backlog) { q.Items[0].State = Cancelled }, "blocked by issue #1, which was cancelled"},
		"cancelled, gone from it":  {Blocker{Issue: 7, Gone: "was cancelled"}, nil, "blocked by issue #7, which was cancelled"},
		"no such issue":            {Blocker{Issue: 99, Gone: "doesn't exist in acme/shop"}, nil, "blocked by issue #99, which doesn't exist in acme/shop"},
	} {
		t.Run(name, func(t *testing.T) {
			q := blockedQ(2)
			if c.setup != nil {
				c.setup(q)
			}
			blockOn(q.Items[1], c.blocker)
			acts := Decide(q, Obs{Now: t0, Boxes: map[string]Box{}})
			assert.NotContains(t, launched(acts), q.Items[1].ID)
			assert.Equal(t, NeedsYou, q.Items[1].State)
			assert.Contains(t, q.Items[1].Note, c.want)
		})
	}
	// Finished and gone from the list (its issue closed): no wait.
	q := blockedQ(1)
	blockOn(q.Items[0], Blocker{Issue: 4, Gone: "done"})
	assert.Equal(t, []int{1}, launched(Decide(q, Obs{Now: t0, Boxes: map[string]Box{}})))
}

// Tasks blocked by each other would each wait for the other forever:
// both need you, with the cycle named so it can be broken.
func TestBlockerCycle(t *testing.T) {
	q := blockedQ(3)
	blockOn(q.Items[0], Blocker{Issue: 2, ID: 2})
	blockOn(q.Items[1], Blocker{Issue: 3, ID: 3})
	blockOn(q.Items[2], Blocker{Issue: 1, ID: 1})
	acts := Decide(q, Obs{Now: t0, Boxes: map[string]Box{}})
	assert.Empty(t, launched(acts))
	for _, it := range q.Items {
		assert.Equal(t, NeedsYou, it.State)
		assert.Contains(t, it.Note, "blocked-by cycle: ")
	}
	assert.Equal(t, "blocked-by cycle: issue #1 -> #2 -> #3 -> #1", q.Items[0].Note)
}

// The blocker check is for a task's first run: a follow-up on its own
// pull request (CI fix, changes asked for) isn't held back.
func TestBlockersDontHoldFollowUps(t *testing.T) {
	q := blockedQ(2)
	it := q.Items[1]
	blockOn(it, Blocker{Issue: 1, ID: 1})
	it.State, it.PR, it.Change, it.Asked = Active, 9, "rename it", t0
	acts := Decide(q, Obs{Now: t0, Boxes: map[string]Box{}, PRs: map[int]*PR{it.ID: {State: "OPEN", Checks: "success", Mergeable: "MERGEABLE"}}})
	assert.Contains(t, launched(acts), it.ID)
}

// stateTasks is fileTasks that also says what became of an issue no
// longer listed, as GitHub does.
type stateTasks struct {
	*fileTasks
	states map[int][2]string // n -> state, comma-separated labels
	asked  []int
}

func (f *stateTasks) IssueState(_ context.Context, _ string, n int) (string, []string, error) {
	f.asked = append(f.asked, n)
	st, ok := f.states[n]
	if !ok {
		return "", nil, fmt.Errorf("#%d: %w", n, fs.ErrNotExist)
	}
	var labels []string
	if st[1] != "" {
		labels = strings.Split(st[1], ",")
	}
	return st[0], labels, nil
}

// The issue's body is the one place a person says what a task waits
// for: "blocked-by: #a, #b" there is read into the item on every load,
// each blocker matched to the backlog's item when it's an open task, and
// otherwise looked up once to see whether it was finished.
func TestLedgerReadsBlockedByFromTheBody(t *testing.T) {
	ctx := context.Background()
	l, f := ledgerLocal(t)
	st := &stateTasks{fileTasks: f, states: map[int][2]string{
		10: {"closed", "onctl:done,repo:api"},
		11: {"open", "onctl:cancelled"},
		12: {"closed", ""},
		13: {"open", "bug"},
	}}
	l.Tasks = func(context.Context) (forge.Tasks, error) { return st, nil }
	for i := 0; i < 9; i++ { // #1..#9: other things in the ledger, not tasks
		f.addIssue("acme/shop", forge.Issue{Title: "not a task"})
	}
	f.issues["acme/shop"] = f.issues["acme/shop"][:9]
	f.addIssue("acme/shop", forge.Issue{Title: "placeholder 10"}) // #10, closed upstream: removed below
	f.addIssue("acme/shop", forge.Issue{Title: "placeholder 11"})
	f.addIssue("acme/shop", forge.Issue{Title: "placeholder 12"})
	f.addIssue("acme/shop", forge.Issue{Title: "placeholder 13"})
	f.addIssue("acme/shop", forge.Issue{Title: "the API field", Labels: []string{Label, "repo:api"}}) // #14
	f.addIssue("acme/shop", forge.Issue{Title: "the web side", Labels: []string{Label, "repo:web"},   // #15
		Body: "Use the new field.\n\nblocked-by: #14, #10\nBlocked-By: #11 #12 #13 #99 #14"})

	q, err := l.Load(ctx)
	require.NoError(t, err)
	var web, api *Item
	for _, it := range q.Items {
		switch it.Repo {
		case "acme/web":
			web = it
		case "acme/api":
			api = it
		}
	}
	require.NotNil(t, web)
	require.NotNil(t, api)
	assert.Equal(t, []Blocker{
		{Issue: 14, ID: api.ID},
		{Issue: 10, Gone: "done"},
		{Issue: 11, Gone: "was cancelled"},
		{Issue: 12, Gone: "was closed without being done"},
		{Issue: 13, Gone: "isn't a backlog task (no onctl label)"},
		{Issue: 99, Gone: "doesn't exist in acme/shop"},
	}, web.BlockedBy)
	assert.Equal(t, []int{10, 11, 12, 13, 99}, st.asked, "only blockers that aren't open tasks are looked up, once each")
	assert.Empty(t, api.BlockedBy)
}
