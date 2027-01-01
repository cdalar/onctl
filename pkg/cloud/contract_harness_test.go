//go:build contract

package cloud

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Each harness below drives one provider's fake the way onctl uses it
// and reports what it saw, by cell name. A cell a harness doesn't report
// stays declared-unproven.

// deliveredBy is how a requested size or image reached the provider: off
// the request when the fake saw it, ignored when it didn't.
func deliveredBy(seen bool) Source {
	if seen {
		return Source{Kind: FromRequest}
	}
	return Source{Kind: "ignored"}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func acHarness(t *testing.T) map[string]any {
	f := &fakeACRunner{}
	p := newTestAC(t, f)
	_, err := p.Deploy(Vm{Name: "run", Type: "3vcpu-1234mb", Image: "contract/image:1"})
	must(t, err)
	run := f.callsTo("run")[0]
	_, err = p.Deploy(Vm{Name: "stop"})
	must(t, err)

	before := len(f.calls)
	must(t, p.Pause(Vm{Name: "stop"}, false))
	pause := PauseKind("unknown")
	var subs []string
	for _, c := range f.calls[before:] {
		subs = append(subs, c[0])
	}
	if slices.Contains(subs, "stop") && !slices.Contains(subs, "rm") && !slices.Contains(subs, "delete") {
		pause = PauseStop
	}
	where, statuses := listing(t, p, "stop")
	return map[string]any{
		"pause":           pause,
		"stopped-in":      where,
		"paused-statuses": statuses,
		"ssh-ready":       sshReadyOf(t, p, "run", "stop"),
		"size":            deliveredBy(argAfter(run, "--cpus") == "3" && argAfter(run, "--memory") == "1234M"),
		"image":           deliveredBy(slices.Contains(run, "contract/image:1")),
	}
}

func boxesHarness(t *testing.T) map[string]any {
	f, p := newFakeBoxes(t)
	_, err := p.Deploy(Vm{Name: "run", Type: "contract-size", Image: "contract-image"})
	must(t, err)
	_, err = p.Deploy(Vm{Name: "stop"})
	must(t, err)
	must(t, p.Pause(Vm{Name: "stop"}, false))
	where, statuses := listing(t, p, "stop")
	created := f.created["run"]
	return map[string]any{
		"stopped-in":      where,
		"paused-statuses": statuses,
		"ssh-ready":       sshReadyOf(t, p, "run", "stop"),
		"size":            deliveredBy(strings.HasSuffix(created, " contract-size")),
		"image":           deliveredBy(strings.HasPrefix(created, "contract-image ")),
	}
}

func chHarness(t *testing.T) map[string]any {
	p, proc, _, _ := newTestCHProvider(t)
	_, err := p.Deploy(Vm{Name: "stop"})
	must(t, err)
	must(t, p.Pause(Vm{Name: "stop"}, false))
	where, statuses := listing(t, p, "stop")
	pause := PauseKind("unknown")
	if _, err := os.Stat(filepath.Join(p.snapshotDir("stop"), "memory-ranges")); err == nil && where != InNeither {
		pause = PauseSnapshotMemory
	}
	_, err = p.Deploy(Vm{Name: "run"})
	must(t, err)
	// A host reboot: the VMM process is gone.
	proc.running = map[int]bool{}
	all, err := p.List()
	must(t, err)
	return map[string]any{
		"pause":           pause,
		"stopped-in":      where,
		"paused-statuses": statuses,
		"reports-dead":    len(all.List) == 1 && all.List[0].Status == "dead",
	}
}

func fcHarness(t *testing.T) map[string]any {
	p, proc, api, _, _ := newTestFCProvider(t)
	_, err := p.Deploy(Vm{Name: "run"})
	must(t, err)
	// Before the pause: the fake process double shares one pid between VMs,
	// so stopping one makes the others look dead.
	ready := sshReadyOf(t, p, "run", "")
	_, err = p.Deploy(Vm{Name: "stop"})
	must(t, err)
	must(t, p.Pause(Vm{Name: "stop"}, false))
	where, statuses := listing(t, p, "stop")
	pause := PauseKind("unknown")
	if len(api.snapshotCalls) == 1 && where != InNeither {
		pause = PauseSnapshotMemory
	}
	proc.running = map[int]bool{}
	all, err := p.List()
	must(t, err)
	dead := false
	for _, vm := range all.List {
		dead = dead || (vm.Name == "run" && vm.Status == "dead")
	}
	return map[string]any{
		"pause":           pause,
		"stopped-in":      where,
		"paused-statuses": statuses,
		"ssh-ready":       ready,
		"reports-dead":    dead,
	}
}
