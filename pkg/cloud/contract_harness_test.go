//go:build contract

package cloud

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	"github.com/cdalar/onctl/internal/fakeec2"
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

func awsHarness(t *testing.T) map[string]any {
	f, svc := fakeec2.New(t, map[string]string{
		// Pause waits until the instance reports stopped.
		"DescribeInstances": reservations(instanceXML("i-2", "stop", "stopped")),
		"StopInstances":     `<instancesSet/>`,
	})
	p := ProviderAws{Client: svc}
	must(t, p.Pause(Vm{ID: "i-2"}, false))
	f.Reply("DescribeInstances", reservations(instanceXML("i-1", "run", "running"), instanceXML("i-2", "stop", "stopped")))
	pause := PauseKind("unknown")
	if called := f.Called(); slices.Contains(called, "StopInstances") && !slices.Contains(called, "TerminateInstances") {
		pause = PauseStop
	}
	where, statuses := listing(t, p, "stop")
	return map[string]any{
		"pause":           pause,
		"stopped-in":      where,
		"paused-statuses": statuses,
		"ssh-ready":       sshReadyOf(t, p, "run", "stop"),
	}
}

func azureHarness(t *testing.T) map[string]any {
	f, p := newFakeARM(t,
		armRow{"POST /virtualMachines/vm1/deallocate", ``},
		armRow{"POST /providers/Microsoft.ResourceGraph/resources", azureGraphReply},
	)
	must(t, p.Pause(Vm{Name: "vm1"}, false))
	reqs := strings.Join(f.requests(), "\n")
	pause := PauseKind("unknown")
	if strings.Contains(reqs, "/virtualMachines/vm1/deallocate") && !strings.Contains(reqs, "DELETE") {
		pause = PauseStop
	}
	// vm2 is the deallocated one in the canned graph reply.
	where, statuses := listing(t, p, "vm2")
	return map[string]any{
		"pause":           pause,
		"stopped-in":      where,
		"paused-statuses": statuses,
		"ssh-ready":       sshReadyOf(t, p, "vm1", "vm2"),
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

func gcpHarness(t *testing.T) map[string]any {
	f, p := newFakeGCP(t, map[string]string{
		"POST " + gcpInstancePath + "/stop":           gcpDone,
		"GET /projects/proj/zones/z1/operations/op-1": gcpDone,
		"GET " + gcpInstancePath:                      gcpInstanceJSON,
	})
	must(t, p.Pause(Vm{Name: "vm1"}, false))
	pause := PauseKind("unknown")
	stopped, deleted := false, false
	for _, r := range f.requests() {
		stopped = stopped || (r.Method == "POST" && strings.HasSuffix(r.Path, "/stop"))
		deleted = deleted || r.Method == "DELETE"
	}
	if stopped && !deleted {
		pause = PauseStop
	}
	return map[string]any{"pause": pause}
}

func openshellHarness(t *testing.T) map[string]any {
	p, sb, _ := newTestOpenShell(OpenShellConfig{})
	sb.add("run", v1.SandboxReady, time.Now())
	sb.add("stop", v1.SandboxReady, time.Now())
	must(t, p.Pause(Vm{Name: "stop"}, false))
	pause := PauseKind("unknown")
	if slices.Contains(sb.calls, "stop stop") && !slices.Contains(sb.calls, "delete stop") {
		pause = PauseStop
	}
	where, statuses := listing(t, p, "stop")
	return map[string]any{
		"pause":           pause,
		"stopped-in":      where,
		"paused-statuses": statuses,
		"ssh-ready":       sshReadyOf(t, p, "run", "stop"),
	}
}

// ovhHarness serves one project whose instances keep their state across
// calls: a running one onctl pauses, and a shelved and an offloaded one.
func ovhHarness(t *testing.T) map[string]any {
	var mu sync.Mutex
	instances := []ovhInstance{
		{ID: "1", Name: "run", Status: ovhStatusActive},
		{ID: "2", Name: "shelved", Status: ovhStatusShelved},
		{ID: "3", Name: "offloaded", Status: ovhStatusShelvedOffloaded},
	}
	var calls []string
	_, client := newOvhFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		const base = "/cloud/project/svc123/instance"
		switch {
		case r.Method == "GET" && r.URL.Path == base:
			_ = json.NewEncoder(w).Encode(instances)
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/shelve"):
			w.WriteHeader(http.StatusOK)
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, base+"/"):
			id := strings.TrimPrefix(r.URL.Path, base+"/")
			for _, inst := range instances {
				if inst.ID == id {
					_ = json.NewEncoder(w).Encode(inst)
					return
				}
			}
			http.NotFound(w, r)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
	})
	p := ProviderOvh{Client: client, Config: testConfig()}
	where, statuses := listing(t, p, "shelved", "offloaded")
	ready := sshReadyOf(t, p, "run", "shelved")
	must(t, p.Pause(Vm{Name: "run"}, false))
	pause := PauseKind("unknown")
	joined := strings.Join(calls, "\n")
	if strings.Contains(joined, "POST /cloud/project/svc123/instance/1/shelve") && !strings.Contains(joined, "DELETE") {
		pause = PauseStop
	}
	return map[string]any{
		"pause":           pause,
		"stopped-in":      where,
		"paused-statuses": statuses,
		"ssh-ready":       ready,
	}
}

func staticHarness(t *testing.T) map[string]any {
	p := newTestStaticProvider(t)
	pause := PauseKind("unknown")
	if errors.Is(p.Pause(Vm{}, false), errStaticUnsupported) {
		pause = PauseUnsupported
	}
	paused, err := p.ListPaused()
	must(t, err)
	where := Listing("unknown")
	if pause == PauseUnsupported && len(paused.List) == 0 {
		where = InNeither
	}
	deploy := Source{Kind: "ignored"}
	if _, err := p.Deploy(Vm{Type: "x", Image: "y"}); errors.Is(err, errStaticUnsupported) {
		deploy = Source{Kind: Unsupported}
	}
	return map[string]any{
		"pause":      pause,
		"stopped-in": where,
		"size":       deploy,
		"image":      deploy,
	}
}

func hetznerHarness(t *testing.T) map[string]any {
	p, calls := fakeHetznerLifecycle(t)
	// A server powered off outside onctl is listed, as "off".
	_, offStatuses := listing(t, p, "off")
	must(t, p.Pause(Vm{Name: "web"}, true))
	pause := PauseKind("unknown")
	joined := strings.Join(calls(), "\n")
	if strings.Contains(joined, "POST /servers/3/actions/create_image") && strings.Contains(joined, "DELETE /servers/3") {
		pause = PauseSnapshotDelete
	}
	where, _ := listing(t, p, "web")
	return map[string]any{
		"pause":           pause,
		"stopped-in":      where,
		"paused-statuses": offStatuses,
	}
}
