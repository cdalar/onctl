package cmd

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The table is how a user picks a provider, so every provider needs its
// row, in words they act on: what pause costs them, and the config key to
// set when a flag isn't taken.
func TestCapabilitiesTable(t *testing.T) {
	var out bytes.Buffer
	writeCapabilitiesTable(&out, cloud.Matrix())
	lines := strings.Split(out.String(), "\n")
	for _, c := range cloud.Matrix() {
		found := false
		for _, l := range lines {
			found = found || strings.HasPrefix(l, c.Provider+" ")
		}
		assert.True(t, found, "no row for %s", c.Provider)
	}
	assert.Equal(t,
		[]string{"hetzner", "snapshots, deletes server", "yes", "yes", "yes", "images, sizes"},
		summaryRow(mustCapabilities(t, "hetzner")))
	assert.Equal(t,
		[]string{"gcp", "stops the VM", "yes", "no, set gcp.type", "no", "sizes"},
		summaryRow(mustCapabilities(t, "gcp")))
	// boxes and openshell work without an onctl.yaml.
	assert.Equal(t, "no", summaryRow(mustCapabilities(t, "boxes"))[2])
	// The summary leaves proof marks to the details.
	assert.NotContains(t, out.String(), " ?")
}

// The details are for contributors: a value the contract suite doesn't
// prove must say so, and a size or image read from a config key names it.
func TestCapabilityDetails(t *testing.T) {
	hetzner := detailRows([]cloud.Capabilities{mustCapabilities(t, "hetzner")})[1]
	assert.Equal(t, "snapshot, delete", hetzner[1])
	assert.Equal(t, "never ?", hetzner[3])
	size, _ := mustCapabilities(t, "gcp").Cell("size")
	assert.Equal(t, "via gcp.type ?", detailValue(size))
	var out bytes.Buffer
	writeDetailsTable(&out, cloud.Matrix())
	assert.Contains(t, out.String(), detailsLegend)
}

// One provider's view carries its summary and its paused statuses, which
// neither table shows.
func TestProviderCapabilitiesShowPausedStatuses(t *testing.T) {
	var out bytes.Buffer
	writeProviderCapabilities(&out, mustCapabilities(t, "ovh"))
	assert.Contains(t, out.String(), "stops the VM")
	assert.Contains(t, out.String(), "SHELVED, SHELVED_OFFLOADED")
}

// The command needs no provider or onctl.yaml, and a wrong name lists the
// right ones.
func TestCapabilitiesCommand(t *testing.T) {
	var out bytes.Buffer
	capabilitiesCmd.SetOut(&out)
	t.Cleanup(func() { capabilitiesCmd.SetOut(nil) })
	require.NoError(t, capabilitiesCmd.RunE(capabilitiesCmd, []string{"fc"}))
	assert.Contains(t, out.String(), "fc")
	err := capabilitiesCmd.RunE(capabilitiesCmd, []string{"nope"})
	assert.ErrorContains(t, err, "one of ac, aws")
}

// The docs page and the README show the table generated from the matrix;
// a declaration change that isn't regenerated there would tell readers
// something the code no longer does. Regenerate the block between the
// capabilities markers with: go run . capabilities --markdown
func TestCapabilitiesDocsMatchTheMatrix(t *testing.T) {
	var want bytes.Buffer
	writeCapabilitiesMarkdown(&want, cloud.Matrix())
	for _, path := range []string{"../docs/docs/capabilities.md", "../README.md"} {
		b, err := os.ReadFile(path)
		require.NoError(t, err)
		doc := string(b)
		_, rest, ok := strings.Cut(doc, "<!-- capabilities:start -->\n")
		require.True(t, ok, "%s: no capabilities:start marker", path)
		got, _, ok := strings.Cut(rest, "<!-- capabilities:end -->")
		require.True(t, ok, "%s: no capabilities:end marker", path)
		assert.Equal(t, want.String(), got, "%s is stale: paste `go run . capabilities --markdown` between its markers", path)
	}
}

func mustCapabilities(t *testing.T, id string) cloud.Capabilities {
	t.Helper()
	c, err := cloud.CapabilitiesOf(id)
	require.NoError(t, err)
	return c
}
