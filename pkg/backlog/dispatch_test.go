package backlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/forge"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeCode is the forge: every pull request is pr, and what was asked of
// it is recorded.
type fakeCode struct {
	mu    sync.Mutex
	pr    *forge.PR
	calls []string
}

func (f *fakeCode) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeCode) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeCode) PR(_ context.Context, repo string, n int, head string) (*forge.PR, error) {
	f.record(fmt.Sprintf("pr %s#%d %s", repo, n, head))
	if f.pr == nil {
		return nil, errors.New("no such pull request")
	}
	pr := *f.pr
	return &pr, nil
}

func (f *fakeCode) RerunFailed(_ context.Context, repo string, id int64) error {
	f.record(fmt.Sprintf("rerun %s %d", repo, id))
	return nil
}

func (f *fakeCode) UpdateBranch(_ context.Context, repo string, n int, head string) error {
	f.record(fmt.Sprintf("update %s#%d %s", repo, n, head))
	return nil
}

func (f *fakeCode) Merge(_ context.Context, repo string, n int, method, head string) error {
	f.record(fmt.Sprintf("merge %s#%d %s %s", repo, n, method, head))
	return nil
}

// fakeBoxes is the boxes server: its boxes are what the test sets, and
// what's deleted is recorded.
type fakeBoxes struct {
	mu      sync.Mutex
	vms     []boxesapi.VM
	deleted []string
}

func (b *fakeBoxes) set(vms ...boxesapi.VM) { b.mu.Lock(); b.vms = vms; b.mu.Unlock() }

func (b *fakeBoxes) List(context.Context, ...string) ([]boxesapi.VM, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.vms), nil
}

func (b *fakeBoxes) Destroy(_ context.Context, name string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.deleted = append(b.deleted, name)
	return nil
}

// dispatcher is a Dispatcher on a backlog file with one item, launching
// with launch.
func dispatcher(t *testing.T, launch func(Action) error) (*Dispatcher, *fakeCode, *fakeBoxes) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "backlog.json")
	require.NoError(t, Update(path, func(q *Backlog) error { q.Add("o/r", "fix the bug", "", 0, time.Now()); return nil }))
	f, b := &fakeCode{}, &fakeBoxes{}
	d := &Dispatcher{Store: File(path), Path: path, Boxes: b, Owner: "here",
		Forge:  func(context.Context) (forge.Code, error) { return f, nil },
		Launch: func(_ context.Context, a Action) error { return launch(a) }}
	return d, f, b
}

// An item goes from a code run to its pull request's CI, a re-run of
// the failed jobs, and a follow-up run when they fail again -- whose
// start deletes the code run's box. One loop runs the passes at a time.
func TestDispatcherPasses(t *testing.T) {
	var mu sync.Mutex
	var launched []Action
	d, f, b := dispatcher(t, func(a Action) error {
		mu.Lock()
		launched = append(launched, a)
		mu.Unlock()
		return nil
	})
	f.pr = &forge.PR{State: "OPEN", Mergeable: "MERGEABLE", Head: "abc123", Base: "main", Checks: "failure", Failed: []string{"Lint", "Test"}, FailedRunIDs: []int64{11}}
	ctx := context.Background()
	load := func() *Item {
		q, err := Load(d.Path)
		require.NoError(t, err)
		return q.Item(1)
	}

	// Pass 1: a code run starts, said once.
	events, err := d.Pass(ctx)
	require.NoError(t, err)
	assert.Equal(t, []Event{{Text: "#1: starting a code run on q1-code-1"}}, events)
	d.wg.Wait()
	require.Len(t, launched, 1)
	assert.Equal(t, Action{Kind: Launch, Item: 1, Repo: "o/r", Box: "q1-code-1", Run: Code, Goal: "fix the bug"}, launched[0])
	it := load()
	require.Equal(t, Active, it.State)
	require.True(t, it.Current().Launched, "a launch that returned is a run that started")
	assert.Zero(t, d.InFlight())

	other := &Dispatcher{Store: d.Store, Path: d.Path, Boxes: b, Owner: "elsewhere", Launch: d.Launch}
	_, err = other.Pass(ctx)
	assert.ErrorAs(t, err, new(ErrLoopHeld), "a second loop is refused while this one holds the backlog")

	// Pass 2: the run is done with a PR. Pass 3: its CI fails -> re-run.
	b.set(boxesapi.VM{Name: "q1-code-1", State: "running", RunStatus: json.RawMessage(`{"status":"done","branch":"boxctl/fix-1","pr_url":"https://github.com/o/r/pull/5"}`)})
	var said []string
	for range 2 {
		events, err := d.Pass(ctx)
		require.NoError(t, err)
		for _, e := range events {
			said = append(said, e.Text)
		}
	}
	assert.Contains(t, said, "#1: pull request o/r#5", "dispatch says a run's pull request opened")
	assert.NotContains(t, said, "#1: CI failed; re-running the failed jobs once", "a re-run is said once, by its action")
	it = load()
	assert.Equal(t, 5, it.PR)
	assert.Equal(t, "boxctl/fix-1", it.Branch)
	assert.Contains(t, f.seen(), "pr o/r#5 boxctl/fix-1")
	assert.Contains(t, f.seen(), "rerun o/r 11")

	// Pass 4: it fails again -> a ci_fix run on #5, and the code run's box goes.
	_, err = d.Pass(ctx)
	require.NoError(t, err)
	d.wg.Wait()
	require.Len(t, launched, 2)
	assert.Equal(t, "q1-ci-2", launched[1].Box)
	assert.Equal(t, CIFix, launched[1].Run)
	assert.Equal(t, 5, launched[1].PR)
	assert.Equal(t, []string{"q1-code-1"}, b.deleted)

	d.Release()
	q, _ := Load(d.Path)
	assert.Empty(t, q.Loop, "the loop is given up")
}

// A done item keeps no box -- the last one too, when a pass has nothing
// open to decide about: its box is deleted all the same.
func TestDispatcherRemovesTheLastItemsBox(t *testing.T) {
	d, _, b := dispatcher(t, func(Action) error { return nil })
	ended := time.Now()
	require.NoError(t, Update(d.Path, func(q *Backlog) error {
		it := q.Item(1)
		it.State, it.PR = Done, 5
		it.Runs = []Run{{Kind: Code, Box: "q1-code-1", Ended: &ended, Outcome: OutcomeDone}}
		return nil
	}))
	b.set(boxesapi.VM{Name: "q1-code-1", State: "paused"}, boxesapi.VM{Name: "not-the-backlogs"})
	events, err := d.Pass(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []string{"q1-code-1"}, b.deleted)
	assert.Equal(t, []Event{{Text: "#1: deleted q1-code-1"}}, events)
}

// A box the server refused isn't the run's fault: the item goes back to
// the queue and new runs wait. Any other failure to start is the run's.
func TestDispatcherLaunchRefusedAndFailed(t *testing.T) {
	answer := errors.New("you have 2 active boxes (a, b)")
	d, _, _ := dispatcher(t, func(Action) error { return answer })
	_, err := d.Pass(context.Background())
	require.NoError(t, err)
	d.wg.Wait()
	q, _ := Load(d.Path)
	it := q.Item(1)
	assert.Equal(t, Queued, it.State)
	assert.Empty(t, it.Runs)
	assert.Positive(t, time.Until(q.Backoff))
	assert.Contains(t, it.Note, "active boxes")

	answer = errors.New("cloning o/r on q2-code-1: exit status 128")
	require.NoError(t, Update(d.Path, func(q *Backlog) error { q.Backoff = time.Time{}; return nil }))
	_, err = d.Pass(context.Background())
	require.NoError(t, err)
	d.wg.Wait()
	q, _ = Load(d.Path)
	run := q.Item(1).Last()
	require.NotNil(t, run)
	assert.Equal(t, OutcomeFailed, run.Outcome)
	assert.Contains(t, run.Error, "cloning")
}

// Stopping the passes doesn't stop a launch halfway: it finishes, and
// Release waits for it to be recorded.
func TestDispatcherLaunchOutlivesThePass(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	d, _, _ := dispatcher(t, nil)
	d.Launch = func(ctx context.Context, _ Action) error {
		close(started)
		<-finish
		return ctx.Err() // a launch that was stopped fails
	}
	ctx, cancel := context.WithCancel(context.Background())
	_, err := d.Pass(ctx)
	require.NoError(t, err)
	<-started
	cancel()
	assert.Equal(t, 1, d.InFlight())
	close(finish)
	d.Release()
	q, _ := Load(d.Path)
	assert.True(t, q.Item(1).Current().Launched)
}

// It merges at the head CI passed on, not whatever the head is now, and
// not before CI has passed.
func TestMerge(t *testing.T) {
	f := &fakeCode{}
	err := Merge(context.Background(), f, &Item{ID: 1, PR: 3, Note: "waiting for CI"}, "squash")
	assert.ErrorContains(t, err, "waiting for CI")
	assert.ErrorContains(t, Merge(context.Background(), f, &Item{ID: 1}, "squash"), "no pull request")
	require.NoError(t, Merge(context.Background(), f, &Item{ID: 1, Repo: "o/r", PR: 3, ReadySHA: "abc"}, "squash"))
	assert.Equal(t, []string{"merge o/r#3 squash abc"}, f.seen())
}

// The engine sees a box's state and the run it reports; a run that
// reported no branch has the one its box was labelled with.
func TestBoxesOf(t *testing.T) {
	got := BoxesOf([]boxesapi.VM{
		{Name: "a", State: "running", RunStatus: json.RawMessage(`{"status":"failed","error":"no","branch":"x"}`)},
		{Name: "b", State: "paused", Labels: map[string]string{"boxctl.branch": "y"}},
	})
	assert.Equal(t, map[string]Box{"a": {State: "running", Status: "failed", Error: "no", Branch: "x"}, "b": {State: "paused", Branch: "y"}}, got)
	assert.True(t, strings.HasPrefix(ErrLoopHeld{"h:1"}.Error(), "another process (h:1)"))
}

// IsRefusal decides whether a failed launch was the server saying "no box
// now" (retry later, the run never was) or a real failure of the run.
func TestIsRefusal(t *testing.T) {
	tests := []struct {
		name string
		msg  string
		want bool
	}{
		{"active boxes limit", "you already have 3 active boxes", true},
		{"server at capacity", "the server is at capacity, try again later", true},
		{"refusal wrapped in a status line", "409 Conflict: at capacity", true},
		{"network error", "dial tcp 10.0.0.1:443: connection refused", false},
		{"auth error", "401 Unauthorized", false},
		{"launch failure", "ssh: handshake failed", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, IsRefusal(tt.msg))
		})
	}
}

// A backlog's summary counts what needs looking at: a ready pull request
// and an item needing you before a running one; done and cancelled
// items aren't open.
func TestTallyOf(t *testing.T) {
	now := time.Now()
	q := &Backlog{}
	q.Add("o/r", "a", "", 0, now)
	ready := q.Add("o/r", "b", "", 0, now)
	ready.State, ready.ReadySHA = Active, "abc"
	needs := q.Add("o/r", "c", "", 0, now)
	needs.State = NeedsYou
	done := q.Add("o/r", "d", "", 0, now)
	done.State = Done
	got := TallyOf(q)
	if got != (Tally{Open: 3, NeedsYou: 1, Ready: 1, Known: true}) {
		t.Errorf("TallyOf = %+v", got)
	}
}
