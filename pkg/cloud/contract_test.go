//go:build contract

package cloud

import (
	"slices"
	"strings"
	"testing"
)

// The contract suite checks the capability matrix against the providers.
// Each provider's harness drives its fake and reports what it observed for
// the cells it can check; Compare then judges every cell of every row. A
// declared value a check contradicts fails, a cell marked proven that
// nothing checks fails, and so does a checked cell still marked unproven.
// What no check reaches is listed at the end, never skipped.
//
// It sits behind the contract build tag so that, for now, a failure here
// shows up red in its own CI job without blocking a merge.
func TestContract(t *testing.T) {
	var unproven []string
	for _, row := range Matrix() {
		t.Run(row.Provider, func(t *testing.T) {
			observed := interfacesOf(t, row.Provider)
			if h := harnesses[row.Provider]; h != nil {
				for name, v := range h(t) {
					observed[name] = v
				}
			}
			for _, cell := range row.Cells() {
				v, checked := observed[cell.Name]
				switch Compare(cell, checked, v) {
				case Agree:
				case NotChecked:
					unproven = append(unproven, row.Provider+"."+cell.Name)
				case Disagree:
					t.Errorf("%s: declared %v, observed %v", cell.Name, cell.Value, v)
				case Unbacked:
					t.Errorf("%s: marked proven, but no check covers it", cell.Name)
				case Stale:
					t.Errorf("%s: checked and agrees? declared %v, observed %v -- mark it proven, or fix it", cell.Name, cell.Value, v)
				}
			}
		})
	}
	slices.Sort(unproven)
	t.Logf("declared but not yet proven (%d):\n  %s", len(unproven), strings.Join(unproven, "\n  "))
}

// harness drives one provider's fake and returns the value it observed
// for each cell it checks, by cell name.
type harness func(t *testing.T) map[string]any

// harnesses has one entry per provider with a fake to drive. Interface
// presence is checked for every provider, by interfacesOf.
var harnesses = map[string]harness{
	"ac":        acHarness,
	"aws":       awsHarness,
	"azure":     azureHarness,
	"boxes":     boxesHarness,
	"ch":        chHarness,
	"fc":        fcHarness,
	"gcp":       gcpHarness,
	"hetzner":   hetznerHarness,
	"openshell": openshellHarness,
	"ovh":       ovhHarness,
	"static":    staticHarness,
}

// providers are each provider's concrete type, as pkg/box builds it, for
// the optional-interface checks.
var providers = map[string]any{
	"ac":        &ProviderAC{},
	"aws":       &ProviderAws{},
	"azure":     &ProviderAzure{},
	"boxes":     &ProviderBoxes{},
	"ch":        &ProviderCH{},
	"fc":        &ProviderFC{},
	"gcp":       &ProviderGcp{},
	"hetzner":   &ProviderHetzner{},
	"openshell": &ProviderOpenShell{},
	"ovh":       &ProviderOvh{},
	"static":    &ProviderStatic{},
}

// interfacesOf observes which optional interfaces the provider implements.
func interfacesOf(t *testing.T, id string) map[string]any {
	p, ok := providers[id]
	if !ok {
		t.Fatalf("no concrete type for %s", id)
	}
	_, images := p.(ImageLister)
	_, sizes := p.(SizeLister)
	_, restart := p.(Restarter)
	_, snapshot := p.(SnapshotDestroyer)
	_, dial := p.(Dialer)
	_, authorize := p.(KeyAuthorizer)
	return map[string]any{
		"list-images":      images,
		"list-sizes":       sizes,
		"restart":          restart,
		"destroy-snapshot": snapshot,
		"dial":             dial,
		"authorize-key":    authorize,
	}
}

// listing is where the VM called name shows up across List and ListPaused,
// and the statuses List gives it (nil when List doesn't have it).
func listing(t *testing.T, p CloudProviderInterface, names ...string) (Listing, []string) {
	t.Helper()
	all, err := p.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	paused, err := p.ListPaused()
	if err != nil {
		t.Fatalf("ListPaused: %v", err)
	}
	var statuses []string
	inList, inPaused := false, false
	for _, vm := range all.List {
		if slices.Contains(names, vm.Name) {
			inList = true
			if !slices.Contains(statuses, vm.Status) {
				statuses = append(statuses, vm.Status)
			}
		}
	}
	for _, vm := range paused.List {
		if slices.Contains(names, vm.Name) {
			inPaused = true
		}
	}
	switch {
	case inList && inPaused:
		return InBoth, statuses
	case inList:
		return InList, statuses
	case inPaused:
		return InListPaused, statuses
	}
	return InNeither, statuses
}

// sshReadyOf is how p's List sets SSHReady, judged from a running VM
// (named running) and a paused one (named paused, or "" for none): from
// status when it follows the running status, never when it stays unset.
func sshReadyOf(t *testing.T, p CloudProviderInterface, running, paused string) Readiness {
	t.Helper()
	all, err := p.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var run, pau *Vm
	for i, vm := range all.List {
		switch vm.Name {
		case running:
			run = &all.List[i]
		case paused:
			pau = &all.List[i]
		}
	}
	if run == nil {
		t.Fatalf("no running VM %s in List", running)
	}
	switch {
	case !run.SSHReady && (pau == nil || !pau.SSHReady):
		return ReadyNever
	case run.SSHReady && (pau == nil || !pau.SSHReady):
		return ReadyFromStatus
	}
	return Readiness("inconsistent")
}
