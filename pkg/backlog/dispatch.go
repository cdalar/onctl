package backlog

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/forge"
	"github.com/cdalar/onctl/pkg/run"
)

// The backlog's loop: what a pass observes and what it does about it.
// The decisions are Decide's; this is the I/O around them. A CLI runs a
// pass every PassEvery while its board is open or its `backlog dispatch`
// runs, and says how a run is launched.

// PassEvery paces the passes.
const PassEvery = 30 * time.Second

// RefusedBackoff is how long new runs wait after the boxes server
// refused a box.
const RefusedBackoff = 2 * time.Minute

// Boxes is what a pass needs of the boxes server: every box, with the
// status its run reports, and deleting one. A *boxesapi.Client is one.
type Boxes interface {
	List(ctx context.Context, labels ...string) ([]boxesapi.VM, error)
	Destroy(ctx context.Context, name string) error
}

// Dispatcher runs the passes of one backlog.
type Dispatcher struct {
	Store Store
	// Path is the backlog file, which holds the loop's claim whichever
	// the Store.
	Path  string
	Boxes Boxes
	// Forge is the forge the pull requests are on; nil for GitHub, with
	// the token gh would use (GitHub).
	Forge func(ctx context.Context) (forge.Code, error)
	// Launch starts a run on a new box named a.Box, returning once it's
	// running there. Its error says why it didn't start: one IsRefusal
	// says of is the server refusing a box, not the run's fault.
	Launch func(ctx context.Context, a Action) error
	// Owner is who this loop is, in the backlog's Loop.
	Owner string

	mu        sync.Mutex
	launching map[string]bool // boxes whose launch is still going
	wg        sync.WaitGroup

	forgeMu sync.Mutex
	code    forge.Code // the forge, once found

	tally Tally // the items as the last pass loaded them
}

// Tally is how many of a backlog's items are where, for a summary.
type Tally struct {
	Open     int // not done or cancelled
	Running  int // with a run on a box now
	NeedsYou int
	Ready    int // a pull request ready to merge
	Known    bool
}

// TallyOf counts q's items.
func TallyOf(q *Backlog) Tally {
	t := Tally{Known: true}
	for _, it := range q.Items {
		if it.State == Done || it.State == Cancelled {
			continue
		}
		t.Open++
		switch {
		case it.ReadySHA != "":
			t.Ready++
		case it.State == NeedsYou:
			t.NeedsYou++
		case it.Current() != nil:
			t.Running++
		}
	}
	return t
}

// Tally is the items as the last pass loaded them; Known is false before one.
func (d *Dispatcher) Tally() Tally {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.tally
}

// SetTally records t, for a backlog loaded outside a pass (another process
// runs them).
func (d *Dispatcher) SetTally(t Tally) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.tally = t
}

// ErrLoopHeld: another process is running the passes.
type ErrLoopHeld struct{ Holder string }

func (e ErrLoopHeld) Error() string {
	return "another process (" + e.Holder + ") is running the backlog"
}

// Event is something a pass did or failed to do, for a board's flash or
// `backlog dispatch`'s output.
type Event struct {
	Text string
	Err  bool
}

// Pass observes, decides and acts once. It returns what it did.
func (d *Dispatcher) Pass(ctx context.Context) ([]Event, error) {
	q, err := d.Store.Load(ctx)
	if err != nil {
		return nil, err
	}
	d.SetTally(TallyOf(q))
	if !hasOpenItems(q) {
		return d.removeClosedBoxes(ctx, q), nil
	}
	now := time.Now()
	obs := Obs{Now: now, PRs: map[int]*PR{}}
	var events []Event
	listCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	vms, lerr := d.Boxes.List(listCtx)
	cancel()
	if lerr != nil {
		events = append(events, Event{"listing boxes: " + lerr.Error(), true})
	} else {
		obs.Boxes = BoxesOf(vms)
	}
	// Each active item's PR, 4 at a time.
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, it := range q.Items {
		if it.State != Active || it.PR == 0 || it.Current() != nil {
			continue
		}
		wg.Add(1)
		go func(id int, repo string, n int, branch string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			pr, err := d.observePR(ctx, repo, n, branch)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				events = append(events, Event{fmt.Sprintf("%s#%d: %v", repo, n, err), true})
				return
			}
			obs.PRs[id] = pr
		}(it.ID, it.Repo, it.PR, it.Branch)
	}
	wg.Wait()

	var acts []Action
	var changes []Event
	err = d.Store.Update(ctx, func(q *Backlog) error {
		if holder, ok := q.Claim(d.Owner, now); !ok {
			return ErrLoopHeld{holder}
		}
		d.mu.Lock()
		obs.Launching = maps.Clone(d.launching)
		d.mu.Unlock()
		before := make(map[int]Item, len(q.Items))
		for _, it := range q.Items {
			before[it.ID] = *it
		}
		acts = Decide(q, obs)
		changes = changes[:0]
		for _, it := range q.Items {
			// A run starting, a re-run or a branch update is said by its
			// action; the note it set says the same.
			if slices.ContainsFunc(acts, func(a Action) bool { return a.Item == it.ID && a.Kind != RemoveBox }) {
				continue
			}
			changes = append(changes, changed(before[it.ID], it)...)
		}
		return nil
	})
	if err != nil {
		return events, err
	}
	events = append(events, changes...)
	for _, a := range acts {
		if e := d.do(ctx, a); e.Text != "" {
			events = append(events, e)
		}
	}
	return events, nil
}

// changed is what became of an item in a pass, for whoever watches the
// passes: its pull request opened, or a new note -- ready to merge,
// merged, or why it needs you.
func changed(was Item, it *Item) []Event {
	var events []Event
	if it.PR != 0 && it.PR != was.PR {
		events = append(events, Event{Text: fmt.Sprintf("#%d: pull request %s#%d", it.ID, it.Repo, it.PR)})
	}
	if it.Note != "" && (it.Note != was.Note || it.State != was.State) {
		if it.State == NeedsYou {
			events = append(events, Event{fmt.Sprintf("#%d: needs you: %s", it.ID, it.Note), true})
		} else {
			events = append(events, Event{Text: fmt.Sprintf("#%d: %s", it.ID, it.Note)})
		}
	}
	return events
}

// removeClosedBoxes is a pass with nothing open: it only deletes the
// boxes done and cancelled items' runs left. Without it the last item
// merged would keep its box until another item was added.
func (d *Dispatcher) removeClosedBoxes(ctx context.Context, q *Backlog) []Event {
	if !slices.ContainsFunc(q.Items, func(it *Item) bool { return len(it.Runs) > 0 }) {
		return nil
	}
	listCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	vms, err := d.Boxes.List(listCtx)
	cancel()
	if err != nil {
		return []Event{{"listing boxes: " + err.Error(), true}}
	}
	obs := Obs{Boxes: BoxesOf(vms)}
	var events []Event
	for _, it := range q.Items {
		for _, a := range removeBoxes(it, obs, "") {
			if e := d.do(ctx, a); e.Text != "" {
				events = append(events, e)
			}
		}
	}
	return events
}

func hasOpenItems(q *Backlog) bool {
	return slices.ContainsFunc(q.Items, func(it *Item) bool {
		return it.State == Queued || it.State == Active
	})
}

// InFlight is how many launches are still going.
func (d *Dispatcher) InFlight() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.launching)
}

// Release gives the loop up (on exit), once launches still going have
// recorded how they went.
func (d *Dispatcher) Release() {
	d.wg.Wait()
	if _, err := os.Stat(d.Path); err != nil {
		return // never used: don't make the file
	}
	_ = Update(d.Path, func(q *Backlog) error { q.Release(d.Owner); return nil })
}

// BoxesOf is what the engine needs of every box: its state, and how the
// run on it went as it reports it.
func BoxesOf(vms []boxesapi.VM) map[string]Box {
	boxes := make(map[string]Box, len(vms))
	for _, vm := range vms {
		b := Box{State: vm.State}
		if st, err := run.ParseReportedStatus(vm.RunStatus); err == nil && st != nil {
			b.Status, b.PRURL, b.PRURLs, b.Branch, b.Error = st.Status, st.PRURL, st.PRURLs, st.Branch, st.Error
		}
		if b.Branch == "" {
			b.Branch = vm.Labels[run.LabelBranch]
		}
		boxes[vm.Name] = b
	}
	return boxes
}

// do carries one action out.
func (d *Dispatcher) do(ctx context.Context, a Action) Event {
	switch a.Kind {
	case Launch:
		d.launch(ctx, a)
		return Event{Text: fmt.Sprintf("#%d: starting a %s run on %s", a.Item, a.Run, a.Box)}
	case RemoveBox:
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if err := d.Boxes.Destroy(ctx, a.Box); err != nil && !strings.Contains(err.Error(), "not found") {
			return Event{fmt.Sprintf("#%d: deleting %s: %v", a.Item, a.Box, err), true}
		}
		return Event{Text: fmt.Sprintf("#%d: deleted %s", a.Item, a.Box)}
	case Rerun:
		code, err := d.forge(ctx)
		if err != nil {
			return Event{fmt.Sprintf("#%d: re-running %s's failed jobs: %v", a.Item, a.Repo, err), true}
		}
		for _, id := range a.RunIDs {
			if err := code.RerunFailed(ctx, a.Repo, id); err != nil {
				return Event{fmt.Sprintf("#%d: re-running %s's failed jobs: %v", a.Item, a.Repo, err), true}
			}
		}
		return Event{Text: fmt.Sprintf("#%d: re-running the failed jobs of %s#%d", a.Item, a.Repo, a.PR)}
	case UpdateBranch:
		code, err := d.forge(ctx)
		if err == nil {
			err = code.UpdateBranch(ctx, a.Repo, a.PR, a.SHA)
		}
		if err != nil {
			return Event{fmt.Sprintf("#%d: updating %s#%d's branch: %v", a.Item, a.Repo, a.PR, err), true}
		}
		return Event{Text: fmt.Sprintf("#%d: updating %s#%d's branch with its base", a.Item, a.Repo, a.PR)}
	}
	return Event{}
}

// launch starts a run in the background and records how it went when
// Launch returns. The launch outlives ctx: stopping the passes mid-launch
// would leave a box half made, so Release waits for it instead.
func (d *Dispatcher) launch(ctx context.Context, a Action) {
	d.mu.Lock()
	if d.launching == nil {
		d.launching = map[string]bool{}
	}
	d.launching[a.Box] = true
	d.mu.Unlock()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		ctx := context.WithoutCancel(ctx)
		err := d.Launch(ctx, a)
		_ = d.Store.Update(ctx, func(q *Backlog) error {
			it := q.Item(a.Item)
			if it == nil {
				return nil
			}
			run := it.Current()
			if run == nil || run.Box != a.Box {
				return nil
			}
			if err == nil {
				run.Launched = true
				return nil
			}
			why := err.Error()
			now := time.Now()
			if IsRefusal(why) {
				// The server said no box now: not the run's fault, so it never was.
				it.Runs = it.Runs[:len(it.Runs)-1]
				if len(it.Runs) == 0 && it.PR == 0 {
					it.State = Queued
				}
				q.Backoff, q.BackoffWhy = now.Add(RefusedBackoff), why
				it.Note = "the boxes server refused a box: " + why
				return nil
			}
			run.Ended, run.Outcome, run.Error = &now, OutcomeFailed, "starting it: "+why
			return nil
		})
		d.mu.Lock()
		delete(d.launching, a.Box)
		d.mu.Unlock()
	}()
}

// IsRefusal: the boxes server's words for a refused box.
func IsRefusal(msg string) bool {
	return strings.Contains(msg, "active boxes") || strings.Contains(msg, "at capacity")
}

// GitHub is github.com, with the token gh would use.
func GitHub(ctx context.Context) (forge.Code, error) {
	token, err := forge.GitHubToken(ctx, "github.com")
	if err != nil {
		return nil, err
	}
	return forge.NewGitHub("github.com", token), nil
}

// forge is Forge, found once.
func (d *Dispatcher) forge(ctx context.Context) (forge.Code, error) {
	d.forgeMu.Lock()
	defer d.forgeMu.Unlock()
	if d.code == nil {
		find := d.Forge
		if find == nil {
			find = GitHub
		}
		code, err := find(ctx)
		if err != nil {
			return nil, err
		}
		d.code = code
	}
	return d.code, nil
}

// observePR asks the forge how pull request n of repo is.
func (d *Dispatcher) observePR(ctx context.Context, repo string, n int, branch string) (*PR, error) {
	code, err := d.forge(ctx)
	if err != nil {
		return nil, err
	}
	p, err := code.PR(ctx, repo, n, branch)
	if err != nil {
		return nil, err
	}
	pr := PR(*p)
	return &pr, nil
}

// Merge merges its pull request at the head CI passed on, not whatever
// its head is now.
func Merge(ctx context.Context, code forge.Code, it *Item, method string) error {
	if it.PR == 0 {
		return fmt.Errorf("#%d has no pull request yet", it.ID)
	}
	if it.ReadySHA == "" {
		note := it.Note
		if note == "" {
			note = "-"
		}
		return fmt.Errorf("#%d isn't ready to merge (%s)", it.ID, note)
	}
	return code.Merge(ctx, it.Repo, it.PR, method, it.ReadySHA)
}
