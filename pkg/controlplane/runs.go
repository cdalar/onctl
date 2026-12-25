// Package controlplane is what a CLI asks about its boxes and runs,
// whichever side they're on: local (any provider, in this process) or a
// boxes server. See docs/plans/control-plane-interface.md.
package controlplane

import (
	"context"
	"sort"
	"strings"
	"sync"

	"github.com/cdalar/onctl/pkg/boxesapi"
	"github.com/cdalar/onctl/pkg/run"
)

// Runs finds the runs on a CLI's boxes, with what each is doing.
type Runs interface {
	List(ctx context.Context) ([]run.Run, error)
}

// Connect is a connection to the box named name for asking it about its
// run (run.StatusScript), nil when it can't be reached. The caller keeps
// connections for as long as it polls.
type Connect func(ctx context.Context, name string) *run.SSH

// Polled finds runs by asking each running box over ssh: the local side,
// where boxes carry no labels and report nothing. One that is paused or
// dead is listed as that.
type Polled struct {
	// Boxes is every box with its state.
	Boxes func(ctx context.Context) ([]run.BoxInfo, error)
	// Ours reports whether a box holds a run of this CLI's, and the
	// repository it was started for: only those are connected to, since
	// connecting gives root ssh on a box (pkg/run/vm), which isn't for
	// boxes the CLI never touched.
	Ours    func(name string) (repo string, ok bool)
	Connect Connect
	// Streams, when set, is where a running box's status comes from
	// while it has a stream there; the others are asked over ssh.
	Streams *Streams
}

func (p *Polled) List(ctx context.Context) ([]run.Run, error) {
	boxes, err := p.Boxes(ctx)
	if err != nil {
		return nil, err
	}
	var names []string
	var known []run.Run // from a stream, or paused or dead: not asked
	repos := map[string]string{}
	for _, b := range boxes {
		repo, ok := p.Ours(b.Name)
		switch {
		case !ok:
		case b.State == "running":
			repos[b.Name] = repo
			if p.Streams != nil {
				if raw, ok := p.Streams.Latest(b.Name); ok {
					if r, ok := run.ParseStatus(b.Name, raw); ok {
						if !run.IsPRURL(r.PR, repo) {
							r.PR = ""
						}
						known = append(known, r)
					}
					continue
				}
			}
			names = append(names, b.Name)
		case b.State == run.Paused || b.State == run.Dead:
			// Its run can be continued: listed, and left as it is.
			known = append(known, run.Run{Box: b.Name, Repo: repo, Status: b.State})
		}
	}
	runs := append(pollAll(ctx, p.Connect, names, func(name string) run.Run { return run.Run{Box: name, Repo: repos[name]} }), known...)
	sortRuns(runs)
	return runs, nil
}

// Server finds runs on a boxes server: its boxes labelled with a run
// (run.LabelRun), what they say from their labels, and the status an
// unattended run's box reports (its run_status) -- so a paused box's run
// is there too, and nothing is connected to. A running box that reports
// nothing (an attended run, in herdr) is asked over ssh, if Connect is
// set: that's how its agent's status (working, blocked, done) is known.
type Server struct {
	Client  *boxesapi.Client
	Connect Connect
}

func (s *Server) List(ctx context.Context) ([]run.Run, error) {
	vms, err := s.Client.List(ctx)
	if err != nil {
		return nil, err
	}
	var runs []run.Run
	var ask []string
	labelled := map[string]run.Run{}
	for _, vm := range vms {
		if vm.Labels[run.LabelRun] == "" {
			continue
		}
		r := fromLabels(vm)
		st, err := run.ParseReportedStatus(vm.RunStatus)
		switch {
		case err != nil:
			r.Err = "its reported status: " + err.Error()
		case st != nil:
			withReported(&r, st)
		case vm.State == "running" && s.Connect != nil:
			labelled[vm.Name] = r
			ask = append(ask, vm.Name)
			continue
		default:
			r.Status = vm.State
		}
		runs = append(runs, r)
	}
	asked := pollAll(ctx, s.Connect, ask, func(name string) run.Run { return labelled[name] })
	for i, r := range asked {
		// What the box says wins; the labels fill in what it didn't.
		l := labelled[r.Box]
		if r.Repo == "" {
			asked[i].Repo = l.Repo
		}
		if r.Dir == "" {
			asked[i].Dir = l.Dir
		}
		if r.Branch == "" {
			asked[i].Branch = l.Branch
		}
		asked[i].Started = l.Started
	}
	runs = append(runs, asked...)
	sortRuns(runs)
	return runs, nil
}

// fromLabels is a run as its box's labels have it.
func fromLabels(vm boxesapi.VM) run.Run {
	l := vm.Labels
	r := run.Run{Box: vm.Name, Repo: l[run.LabelRepo], Dir: l[run.LabelProject], Branch: l[run.LabelBranch], Started: vm.CreatedAt}
	if r.Dir == "" && r.Repo != "" {
		repos := strings.Split(r.Repo, ",")
		_, r.Dir = run.RepoDirs(repos)
	}
	return r
}

// withReported fills r in from what its box reported.
func withReported(r *run.Run, st *run.ReportedStatus) {
	r.Status, r.Err = st.Status, st.Error
	if st.Branch != "" {
		r.Branch = st.Branch
	}
	if run.IsPRURL(st.PRURL, r.Repo) {
		r.PR = st.PRURL
	}
}

// pollAll asks the boxes named over ssh, at once, for their runs. A box
// that can't be reached isn't listed; one that can but fails is listed
// with its error, on top of what unasked says about it.
func pollAll(ctx context.Context, connect Connect, names []string, unasked func(name string) run.Run) []run.Run {
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		out []run.Run
	)
	for _, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b := connect(ctx, name)
			if b == nil {
				return
			}
			raw, err := b.Output(ctx, run.StatusScript())
			r, ok := run.ParseStatus(name, string(raw))
			if err != nil {
				r, ok = unasked(name), true
				r.Err = lastLine(err.Error())
			}
			if !ok {
				return
			}
			if !run.IsPRURL(r.PR, unasked(name).Repo) {
				r.PR = ""
			}
			mu.Lock()
			out = append(out, r)
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

func sortRuns(runs []run.Run) {
	sort.Slice(runs, func(i, j int) bool { return runs[i].Box < runs[j].Box })
}

// lastLine is an error's last line: ssh's says what went wrong.
func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		return s[i+1:]
	}
	return s
}
