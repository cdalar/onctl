package backlog

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/forge"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// memForge is a forge's issues in memory. Its comments are by as.
type memForge struct {
	as     string
	issues map[string][]*forge.Issue
	closed map[string]bool
	calls  []string
}

func newMemForge() *memForge {
	return &memForge{as: "me", issues: map[string][]*forge.Issue{}, closed: map[string]bool{}}
}

func (f *memForge) issue(repo string, n int) *forge.Issue {
	for _, is := range f.issues[repo] {
		if is.Number == n {
			return is
		}
	}
	return nil
}

func (f *memForge) Issues(_ context.Context, repo, label string) ([]forge.Issue, error) {
	var out []forge.Issue
	for _, is := range f.issues[repo] {
		if !f.closed[fmt.Sprintf("%s#%d", repo, is.Number)] && slices.Contains(is.Labels, label) {
			c := *is
			c.Labels, c.Comments = slices.Clone(is.Labels), slices.Clone(is.Comments)
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *memForge) NewIssue(_ context.Context, repo, title, body string, labels []string) (*forge.Issue, error) {
	f.calls = append(f.calls, "new "+repo+" "+strings.Join(labels, ","))
	is := &forge.Issue{Number: len(f.issues[repo]) + 1, Title: title, Body: body, Labels: slices.Clone(labels)}
	f.issues[repo] = append(f.issues[repo], is)
	return is, nil
}

func (f *memForge) Relabel(_ context.Context, repo string, n int, add, remove []string) error {
	f.calls = append(f.calls, fmt.Sprintf("relabel %s#%d +%s -%s", repo, n, strings.Join(add, ","), strings.Join(remove, ",")))
	is := f.issue(repo, n)
	is.Labels = append(is.Labels, add...)
	is.Labels = slices.DeleteFunc(is.Labels, func(l string) bool { return slices.Contains(remove, l) })
	return nil
}

func (f *memForge) Comment(_ context.Context, repo string, n int, body string) error {
	line, _, _ := strings.Cut(body, "\n")
	f.calls = append(f.calls, fmt.Sprintf("comment %s#%d %s", repo, n, line))
	is := f.issue(repo, n)
	is.Comments = append(is.Comments, forge.Comment{ID: int64(len(is.Comments) + 1), Author: f.as, Body: body})
	return nil
}

func (f *memForge) Close(_ context.Context, repo string, n int) error {
	f.calls = append(f.calls, fmt.Sprintf("close %s#%d", repo, n))
	f.closed[fmt.Sprintf("%s#%d", repo, n)] = true
	return nil
}

func (f *memForge) Me(context.Context) (string, error) { return f.as, nil }

func issueStore(t *testing.T, f *memForge, repos ...string) *Issues {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	return &Issues{Tasks: f, Repos: repos, Path: filepath.Join(t.TempDir(), "backlog.json"), Me: "me", Now: func() time.Time { return now }}
}

// sameItem compares items as the store keeps them: Updated is when it was
// read, not part of the item.
func sameItem(t *testing.T, want, got *Item) {
	t.Helper()
	w, g := *want, *got
	w.Updated, g.Updated = time.Time{}, time.Time{}
	assert.Equal(t, w, g)
}

// Whatever a pass leaves an item as is what the next one reads back from
// its issue -- the run, its outcome, the PR, the head it's ready at --
// since nothing else holds it: that's what makes attempt counts and
// ready-to-merge survive a restart, or another machine.
func TestAnItemIsWhatItsIssueSays(t *testing.T) {
	f := newMemForge()
	s := issueStore(t, f, "acme/api")
	ctx := t.Context()
	now := s.now()

	require.NoError(t, s.Update(ctx, func(q *Backlog) error {
		it := q.Add("acme/api", "bump Go\n\nand fix what breaks -->", "opus", 2, now)
		it.Harness = "visual"
		return nil
	}))
	assert.Equal(t, []string{"new acme/api onctl,onctl:queued,onctl:p2", "comment acme/api#1 onctl: queued"}, f.calls, "it's in the backlog as soon as the issue is")
	assert.Equal(t, "bump Go", f.issue("acme/api", 1).Title)

	var want *Item
	require.NoError(t, s.Update(ctx, func(q *Backlog) error {
		require.Len(t, q.Items, 1)
		it := q.Items[0]
		assert.Equal(t, "bump Go\n\nand fix what breaks -->", it.Goal, "a marker's text can't end it early")
		it.State = Active
		ended := now.Add(time.Hour)
		it.Runs = append(it.Runs, Run{Kind: Code, Box: "q1-code-1", Started: now, Launched: true, Ended: &ended, Outcome: OutcomeDone})
		it.Branch, it.PR, it.ReadySHA, it.Reruns = "boxctl/bump", 7, "abc", []string{"h1"}
		it.Note = "ready to merge"
		want = cloneItem(it)
		return nil
	}))
	q, err := s.Load(ctx)
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	sameItem(t, want, q.Items[0])
	assert.Equal(t, []string{"onctl", "onctl:p2", "onctl:active"}, f.issue("acme/api", 1).Labels)
}

// A state change adds the new label before taking the old one off, and
// a pass that changes nothing writes nothing: a pass every 30 seconds
// mustn't fill the issue with comments.
func TestOnlyWhatChangedIsWritten(t *testing.T) {
	f := newMemForge()
	s := issueStore(t, f, "acme/api")
	require.NoError(t, s.Update(t.Context(), func(q *Backlog) error { q.Add("acme/api", "g", "", 0, s.now()); return nil }))
	f.calls = nil
	require.NoError(t, s.Update(t.Context(), func(q *Backlog) error { return nil }))
	assert.Empty(t, f.calls)

	require.NoError(t, s.Update(t.Context(), func(q *Backlog) error {
		q.Items[0].State = NeedsYou
		q.Items[0].Note = "out of attempts"
		return nil
	}))
	assert.Equal(t, []string{"relabel acme/api#1 +onctl:needs-you -onctl:queued", "comment acme/api#1 onctl: needs_you: out of attempts"}, f.calls)
}

// A run is said to start once: its launch returning (Launched) is still
// recorded, since the issue is the run's only record, but in words that
// don't read as a second start (an e2e run's issue had two).
func TestARunStartsOnce(t *testing.T) {
	f := newMemForge()
	s := issueStore(t, f, "acme/api")
	now := s.now()
	require.NoError(t, s.Update(t.Context(), func(q *Backlog) error { q.Add("acme/api", "g", "", 0, now); return nil }))
	require.NoError(t, s.Update(t.Context(), func(q *Backlog) error {
		q.Items[0].Runs = append(q.Items[0].Runs, Run{Kind: Code, Box: "q1-code-1", Started: now})
		return nil
	}))
	f.calls = nil
	require.NoError(t, s.Update(t.Context(), func(q *Backlog) error {
		q.Items[0].Runs[0].Launched = true
		return nil
	}))
	assert.Equal(t, []string{"comment acme/api#1 onctl: the code run on q1-code-1 is going"}, f.calls)
	q, err := s.Load(t.Context())
	require.NoError(t, err)
	assert.True(t, q.Items[0].Runs[0].Launched, "still recorded")
}

// The fields that decide what happens -- the head a merge goes in at
// above all -- are read only from the store's own comments: anyone who
// can comment on the issue could write a marker.
func TestOnlyTheStoresOwnCommentsCount(t *testing.T) {
	f := newMemForge()
	s := issueStore(t, f, "acme/api")
	require.NoError(t, s.Update(t.Context(), func(q *Backlog) error { q.Add("acme/api", "g", "", 0, s.now()); return nil }))
	f.as = "mallory"
	require.NoError(t, f.Comment(t.Context(), "acme/api", 1, comment("lgtm", marker{Item: &itemFields{Goal: "rm -rf /", ReadySHA: "evil", PR: 9}})))
	q, err := s.Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "g", q.Items[0].Goal)
	assert.Empty(t, q.Items[0].ReadySHA)
	assert.Zero(t, q.Items[0].PR)
}

// An issue someone labels onctl is a queued task, its title and body the
// goal. The goal is kept as it was then: an edit to the issue afterwards
// isn't taken up by a run already on its way.
func TestALabelledIssueIsATask(t *testing.T) {
	f := newMemForge()
	f.issues["acme/api"] = []*forge.Issue{{Number: 5, Title: "docs", Body: "write them", Labels: []string{"onctl", "bug"}}}
	s := issueStore(t, f, "acme/api")
	q, err := s.Load(t.Context())
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	assert.Equal(t, Queued, q.Items[0].State)
	assert.Equal(t, "docs\n\nwrite them", q.Items[0].Goal)
	assert.Empty(t, f.calls, "reading writes nothing")

	require.NoError(t, s.Update(t.Context(), func(q *Backlog) error { return nil }))
	f.issue("acme/api", 5).Body = "something else entirely"
	q, _ = s.Load(t.Context())
	assert.Equal(t, "docs\n\nwrite them", q.Items[0].Goal)
	assert.Equal(t, []string{"onctl", "bug", "onctl:queued"}, f.issue("acme/api", 5).Labels, "its own labels are left alone")
}

// A merged item's issue is closed and a cancelled one leaves the backlog
// (its onctl label goes), so neither is read on every pass from then on
// -- but only once a pass has seen it finished, since that pass deletes
// its boxes: gone at once, they'd be left running.
func TestDoneAndCancelledLeaveTheBacklog(t *testing.T) {
	f := newMemForge()
	s := issueStore(t, f, "acme/api")
	require.NoError(t, s.Update(t.Context(), func(q *Backlog) error {
		q.Add("acme/api", "a", "", 0, s.now())
		q.Add("acme/api", "b", "", 0, s.now())
		return nil
	}))
	require.NoError(t, s.Update(t.Context(), func(q *Backlog) error {
		q.Item(1).State = Done
		q.Item(2).State = Cancelled
		return nil
	}))
	q, err := s.Load(t.Context())
	require.NoError(t, err)
	assert.Len(t, q.Items, 2, "still there for the pass that deletes their boxes")
	assert.NotContains(t, f.calls, "close acme/api#1")

	require.NoError(t, s.Update(t.Context(), func(q *Backlog) error { return nil }))
	assert.Contains(t, f.calls, "close acme/api#1")
	assert.Equal(t, []string{"onctl:cancelled"}, f.issue("acme/api", 2).Labels)
	q, err = s.Load(t.Context())
	require.NoError(t, err)
	assert.Empty(t, q.Items)
}

// IDs are the store's own: the same issue keeps its ID, issue numbers
// that clash across repositories don't, and an issue first seen by a
// read doesn't get an ID a later one is given too.
func TestItemIDs(t *testing.T) {
	f := newMemForge()
	f.issues["acme/api"] = []*forge.Issue{{Number: 1, Title: "a", Labels: []string{"onctl"}}}
	f.issues["acme/web"] = []*forge.Issue{{Number: 1, Title: "b", Labels: []string{"onctl"}}}
	s := issueStore(t, f, "acme/api", "acme/web")
	q, err := s.Load(t.Context())
	require.NoError(t, err)
	ids := map[string]int{}
	for _, it := range q.Items {
		ids[it.Repo] = it.ID
	}
	assert.Equal(t, map[string]int{"acme/api": 1, "acme/web": 2}, ids)

	require.NoError(t, s.Update(t.Context(), func(q *Backlog) error {
		assert.Equal(t, 3, q.Add("acme/api", "c", "", 0, s.now()).ID)
		return nil
	}))
	q, _ = s.Load(t.Context())
	got := map[int]string{}
	for _, it := range q.Items {
		got[it.ID] = it.Goal
	}
	assert.Equal(t, map[int]string{1: "a", 2: "b", 3: "c"}, got)
}

// fn failing writes nothing anywhere.
func TestAFailedUpdateWritesNothing(t *testing.T) {
	f := newMemForge()
	s := issueStore(t, f, "acme/api")
	err := s.Update(t.Context(), func(q *Backlog) error {
		q.Add("acme/api", "g", "", 0, s.now())
		return fmt.Errorf("no")
	})
	assert.Error(t, err)
	assert.Empty(t, f.calls)
}

// Importing a backlog file carries its open items on as issues, runs and
// all, so attempts already used stay used; what's finished stays behind.
// The file keeps every item, the moved ones cancelled with where they
// went, so going back to the file never runs one twice.
func TestImportCarriesTheFileOn(t *testing.T) {
	f := newMemForge()
	s := issueStore(t, f, "acme/api")
	now := s.now()
	ended := now.Add(-time.Hour)
	file := []*Item{
		{ID: 4, Repo: "acme/api", Goal: "fix it", State: Active, PR: 3, Branch: "boxctl/fix", Created: now,
			Runs: []Run{{Kind: Code, Box: "q4-code-1", Started: now.Add(-2 * time.Hour), Ended: &ended, Outcome: OutcomeFailed}, {Kind: Code, Box: "q4-code-2", Started: now}}},
		{ID: 5, Repo: "acme/api", Goal: "merged", State: Done},
		{ID: 6, Repo: "acme/other", Goal: "elsewhere", State: Queued},
	}
	require.NoError(t, Update(s.Path, func(q *Backlog) error { q.Items, q.Next = file, 6; return nil }))
	opened, err := s.Import(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"acme/api#1"}, opened)

	q, err := s.Load(t.Context())
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	want := cloneItem(file[0])
	want.ID = 7
	sameItem(t, want, q.Items[0])
	assert.Equal(t, 1, q.Items[0].Used(Code), "the failed attempt still counts")

	left, err := Load(s.Path)
	require.NoError(t, err)
	states := map[int]string{}
	for _, it := range left.Items {
		states[it.ID] = string(it.State) + " " + it.Note
	}
	assert.Equal(t, map[int]string{4: "cancelled moved to acme/api#1", 5: "done ", 6: "queued "}, states)
}

// A goal whose first line is a title (the tui asks a model for one) opens
// an issue under that title with the rest as its body: the title isn't
// said twice on GitHub, and the goal reads back whole.
func TestGoalTitleIsTheIssueTitle(t *testing.T) {
	f := newMemForge()
	s := issueStore(t, f, "acme/api")
	goal := "Fix Escape in provider selection\n\nafter entering the settings, escape in the provider list goes home"
	require.NoError(t, s.Update(t.Context(), func(q *Backlog) error { q.Add("acme/api", goal, "", 0, s.now()); return nil }))
	is := f.issue("acme/api", 1)
	assert.Equal(t, "Fix Escape in provider selection", is.Title)
	assert.Equal(t, "after entering the settings, escape in the provider list goes home", is.Body)
	q, err := s.Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, goal, q.Items[0].Goal)

	// One line, too long for a title: the body keeps all of it.
	long := strings.Repeat("word ", 40)
	require.NoError(t, s.Update(t.Context(), func(q *Backlog) error { q.Add("acme/api", long+"\nmore", "", 0, s.now()); return nil }))
	assert.Equal(t, long+"\nmore", f.issue("acme/api", 2).Body)
}
