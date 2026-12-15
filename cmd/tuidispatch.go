package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/cdalar/onctl/pkg/backlog"
)

// The tui runs `onctl backlog dispatch`'s passes itself, in the
// background, for as long as it's open on boxes -- so the backlog moves
// without a terminal of its own. Only one process runs the passes (the
// claim in backlog.json): while another does (a dispatch in a terminal,
// another tui), the tui leaves them to it and watches, and takes over
// once that one stops. Runs already on boxes carry on whatever happens
// here; quitting waits only for runs still being started.
//
// The passes need what a run can't ask for: Claude's login (onctl agent
// login) and the GitHub token runs keep on their boxes --
// ONCTL_GITHUB_TOKEN, git's for github.com, or the saved one; without
// any, :backlog asks for it once.

// dispatchState is what the tui's dispatcher is doing.
type dispatchState int

const (
	dispatchStarting   dispatchState = iota // no pass yet
	dispatchHere                            // running the passes
	dispatchElsewhere                       // another process runs them
	dispatchNeedsToken                      // waiting for the GitHub token
	dispatchCant                            // can't run them: why says
)

// tuiDispatch runs the passes in a goroutine; the model reads what they
// did on its tick (drain).
type tuiDispatch struct {
	path  string // backlog.json, which holds the claim
	owner string // this process, in the claim
	every time.Duration
	// token is the saved GitHub token, "" for none; start makes the
	// dispatcher with it, its error why the passes can't run here.
	token func() (string, error)
	start func(token string) (*backlog.Dispatcher, error)

	kick   chan struct{}
	cancel context.CancelFunc
	done   chan struct{}

	mu    sync.Mutex
	d     *backlog.Dispatcher
	state dispatchState
	why   string // dispatchElsewhere: who; dispatchCant: why
	news  []backlog.Event
	log   []string // the last tuiDispatchLogLines things it did, for :backlog's l
}

const tuiDispatchLogLines = 200

// newTUIDispatch is the tui's dispatcher on project's backlog ("" this
// machine's own), with the credentials `onctl backlog dispatch` uses. nil
// off boxes: the backlog's runs go on boxes.
var newTUIDispatch = func(project string) *tuiDispatch {
	if !onBoxes() {
		return nil
	}
	l := backlogLocalFor(project)
	host, _ := os.Hostname()
	return &tuiDispatch{
		path:  l.Path,
		owner: fmt.Sprintf("%s:%d (onctl's tui)", host, os.Getpid()),
		every: backlog.PassEvery,
		token: savedBacklogToken,
		start: func(token string) (*backlog.Dispatcher, error) {
			env, apiKey, err := claudeEnv(claudeAuthToken)
			if err != nil && os.Getenv("ANTHROPIC_API_KEY") != "" {
				env, apiKey, err = claudeEnv(claudeAuthAPIKey)
			}
			if err != nil {
				return nil, err
			}
			launch, err := backlogLaunch(l, env, apiKey, token)
			if err != nil {
				return nil, err
			}
			return &backlog.Dispatcher{Store: l, Path: l.Path, Boxes: newClient(), Launch: launch}, nil
		},
	}
}

// run starts the passes: one now, then every t.every or on a kick.
func (t *tuiDispatch) run() {
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel, t.done, t.kick = cancel, make(chan struct{}), make(chan struct{}, 1)
	go func() {
		defer close(t.done)
		for {
			t.pass(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.kick:
			case <-time.After(t.every):
			}
		}
	}()
}

// pass is one pass, unless the passes can't run here or another process
// runs them.
func (t *tuiDispatch) pass(ctx context.Context) {
	t.mu.Lock()
	d := t.d
	t.mu.Unlock()
	if d == nil {
		token, err := t.token()
		switch {
		case err != nil:
			t.set(dispatchCant, "reading the GitHub token: "+err.Error())
			return
		case token == "":
			t.set(dispatchNeedsToken, "")
			return
		}
		if d, err = t.start(token); err != nil {
			t.set(dispatchCant, err.Error())
			return
		}
		d.Owner = t.owner
		t.mu.Lock()
		t.d = d
		t.mu.Unlock()
	}
	// Asked before the pass, which looks at every PR first.
	if q, err := backlog.Load(t.path); err == nil && q.Loop != "" && q.Loop != t.owner && time.Since(q.LoopSeen) < backlog.LoopStale {
		// Counted here all the same, for :projects' BACKLOG.
		if items, err := d.Store.Load(ctx); err == nil {
			d.SetTally(backlog.TallyOf(items))
		}
		t.set(dispatchElsewhere, q.Loop)
		return
	}
	events, err := d.Pass(ctx)
	var held backlog.ErrLoopHeld
	if errors.As(err, &held) {
		t.set(dispatchElsewhere, held.Holder)
		return
	}
	if err != nil && ctx.Err() == nil {
		events = append(events, backlog.Event{Text: err.Error(), Err: true})
	}
	t.set(dispatchHere, "")
	t.add(events...)
}

// set records the state, logging a change.
func (t *tuiDispatch) set(s dispatchState, why string) {
	t.mu.Lock()
	changed := s != t.state || why != t.why
	t.state, t.why = s, why
	t.mu.Unlock()
	if changed {
		t.add(backlog.Event{Text: t.label(s, why), Err: s == dispatchCant})
	}
}

func (t *tuiDispatch) add(events ...backlog.Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, e := range events {
		t.news = append(t.news, e)
		line := time.Now().Format("15:04:05") + " "
		if e.Err {
			line += "warning: "
		}
		t.log = append(t.log, line+e.Text)
	}
	if n := len(t.log) - tuiDispatchLogLines; n > 0 {
		t.log = t.log[n:]
	}
}

// label says what state s means, for the log and the flash.
func (t *tuiDispatch) label(s dispatchState, why string) string {
	switch s {
	case dispatchHere:
		return "running the backlog's passes here"
	case dispatchElsewhere:
		return "another process (" + why + ") runs the backlog: watching it"
	case dispatchNeedsToken:
		return "dispatch needs the GitHub token runs keep on their boxes: g in :backlog gives it"
	case dispatchCant:
		return "can't run the backlog here: " + why
	}
	return "starting"
}

// drain is what the passes did since the last drain, and the state now.
func (t *tuiDispatch) drain() ([]backlog.Event, dispatchState, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	news := t.news
	t.news = nil
	return news, t.state, t.why
}

// status is the state now, without taking what the passes did.
func (t *tuiDispatch) status() (dispatchState, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state, t.why
}

// tally is the backlog's items as last counted; Known is false before.
func (t *tuiDispatch) tally() backlog.Tally {
	t.mu.Lock()
	d := t.d
	t.mu.Unlock()
	if d == nil {
		return backlog.Tally{}
	}
	return d.Tally()
}

// lines is the log, oldest first.
func (t *tuiDispatch) lines() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.log...)
}

// setToken saves the GitHub token and starts the passes with it.
func (t *tuiDispatch) setToken(token string) (string, error) {
	where, err := saveBacklogToken(token)
	if err != nil {
		return "", err
	}
	select {
	case t.kick <- struct{}{}:
	default:
	}
	return where, nil
}

// tuiDispatches are the tui's dispatchers, by project repository ("" for
// this machine's own backlog): every project made active here is
// dispatched, not only the one shown, so switching project leaves the
// other's backlog moving. nil off boxes.
type tuiDispatches map[string]*tuiDispatch

// startTUIDispatches starts this machine's backlog's dispatcher and each
// project's made active here, but those x stopped.
func startTUIDispatches() tuiDispatches {
	ds := tuiDispatches{}
	for _, p := range append([]string{""}, madeActiveHere()...) {
		if p != "" && dispatchStopped(p) {
			continue
		}
		if !ds.start(p) {
			return nil // off boxes
		}
	}
	return ds
}

// start starts project's dispatcher unless it runs already; false off
// boxes.
func (ds tuiDispatches) start(project string) bool {
	if ds == nil {
		return false
	}
	if ds[strings.ToLower(project)] != nil {
		return true
	}
	d := newTUIDispatch(project)
	if d == nil {
		return false
	}
	d.run()
	ds[strings.ToLower(project)] = d
	return true
}

// of is project's dispatcher, nil when it isn't dispatched here.
func (ds tuiDispatches) of(project string) *tuiDispatch {
	return ds[strings.ToLower(project)]
}

// stopAll stops every dispatcher, as quitting does.
func (ds tuiDispatches) stopAll(out io.Writer) {
	for _, d := range ds {
		d.stop(out)
	}
}

// stop ends the passes, waiting for runs still being started (saying so
// on out), and gives the claim up for the next process.
func (t *tuiDispatch) stop(out io.Writer) {
	t.cancel()
	<-t.done
	t.mu.Lock()
	d := t.d
	t.mu.Unlock()
	if d == nil {
		return
	}
	if n := d.InFlight(); n > 0 {
		_, _ = fmt.Fprintf(out, "Waiting for %d backlog run(s) being started; runs already on boxes carry on.\n", n)
	}
	d.Release()
}
