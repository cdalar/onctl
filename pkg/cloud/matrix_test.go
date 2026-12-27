package cloud

import (
	"errors"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Callers look providers up by the ids box.Providers lists; a provider with
// no row would leave them guessing, and a stray row would describe nothing.
func TestMatrixHasOneRowPerProvider(t *testing.T) {
	want := []string{"ac", "aws", "azure", "boxes", "ch", "fc", "gcp", "hetzner", "openshell", "ovh", "static"}
	var got []string
	for _, c := range Matrix() {
		got = append(got, c.Provider)
	}
	assert.ElementsMatch(t, want, got)
	assert.Len(t, got, len(want), "a provider has two rows")
}

// An id with no row must say so, not look like a provider that can do
// nothing.
func TestCapabilitiesOfUnknownProvider(t *testing.T) {
	_, err := CapabilitiesOf("nope")
	assert.True(t, errors.Is(err, ErrNoCapabilities))
}

// Enumerating one provider's row is how an embedder learns what it can do
// without probing it.
func TestCellsOfOneProvider(t *testing.T) {
	c, err := CapabilitiesOf("hetzner")
	require.NoError(t, err)
	pause, ok := c.Cell("pause")
	require.True(t, ok)
	assert.Equal(t, PauseSnapshotDelete, pause.Value)
	snap, ok := c.Cell("destroy-snapshot")
	require.True(t, ok)
	assert.Equal(t, true, snap.Value)
	assert.Len(t, c.Cells(), 15)
}

// Enumerating across providers answers "who can do X".
func TestProvidersWithACapability(t *testing.T) {
	assert.ElementsMatch(t, []string{"boxes", "openshell"}, ProvidersWith("dial", true))
	assert.ElementsMatch(t, []string{"ch", "fc"}, ProvidersWith("reports-dead", true))
}

// Callers ask the matrix which providers make their VMs on this machine,
// and which OS it has to be, in place of naming fc, ch and ac: a provider
// missing here is offered on a host that can't run it, and its idle
// sessions are never paused.
func TestLocalProvidersAndTheirHost(t *testing.T) {
	assert.ElementsMatch(t, []string{"ch", "fc"}, ProvidersWith("host-os", "linux"))
	assert.ElementsMatch(t, []string{"ac"}, ProvidersWith("host-os", "darwin"))
	var local []string
	for _, c := range Matrix() {
		if c.Local() {
			local = append(local, c.Provider)
		}
	}
	assert.ElementsMatch(t, []string{"ac", "ch", "fc"}, local)
}

// The verdicts are the contract suite's whole judgment: a wrong declaration
// has to fail, and so does a claim nothing backs or a mark left stale.
func TestCompare(t *testing.T) {
	proven := NamedCell{Name: "pause", Value: PauseStop, Proven: true}
	unproven := NamedCell{Name: "pause", Value: PauseStop}

	// hetzner declared as stopping when its fake shows a snapshot and delete
	assert.Equal(t, Disagree, Compare(proven, true, PauseSnapshotDelete))
	assert.Equal(t, Agree, Compare(proven, true, PauseStop))
	assert.Equal(t, Unbacked, Compare(proven, false, nil))
	assert.Equal(t, Stale, Compare(unproven, true, PauseStop))
	assert.Equal(t, NotChecked, Compare(unproven, false, nil))

	statuses := NamedCell{Name: "paused-statuses", Value: []string{"stopped"}, Proven: true}
	assert.Equal(t, Agree, Compare(statuses, true, []string{"stopped"}))
	assert.Equal(t, Disagree, Compare(statuses, true, []string{"stopped", "off"}))
}

// A caller that trusts only proven cells reads an unproven capability as
// absent, while the plain row still answers from the declaration.
func TestProvenOnly(t *testing.T) {
	c := Capabilities{
		Provider:  "x",
		ListSizes: Cell[bool]{Value: true},
		Dial:      Cell[bool]{Value: true, Proven: true},
		Pause:     Cell[PauseKind]{Value: PauseStop},
	}
	p := c.ProvenOnly()
	assert.True(t, c.ListSizes.Value)
	assert.False(t, p.ListSizes.Value)
	assert.True(t, p.Dial.Value)
	assert.Equal(t, PauseKind(""), p.Pause.Value)
	assert.Equal(t, "x", p.Provider)
}

// The contract suite walks Cells() and nothing else, so a cell added to
// Capabilities but not to Cells() would never be checked or reported.
func TestCellsCoverEveryField(t *testing.T) {
	var c Capabilities
	fields := reflect.TypeOf(c).NumField() - 1 // all but Provider
	assert.Len(t, c.Cells(), fields)
	for _, nc := range c.Cells() {
		c.markProven(nc.Name) // panics on a name markProven doesn't know
	}
}
