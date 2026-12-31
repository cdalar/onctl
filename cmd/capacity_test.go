package cmd

import (
	"bytes"
	"errors"
	"testing"

	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/cdalar/onctl/pkg/run/vm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// onMachine is the fc provider on a machine of 32 GiB, with no agent
// settings of the test's own user.
func onMachine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	oldProvider, oldRead := cloudProvider, readMachine
	cloudProvider = "fc"
	readMachine = func() vm.Machine {
		return vm.Machine{Hostname: "box-host", CPUs: 8, MemMiB: 32 << 10, DiskMiB: 500 << 10, DiskFreeMiB: 100 << 10}
	}
	t.Cleanup(func() { cloudProvider, readMachine = oldProvider, oldRead })
}

func capacityText(t *testing.T, f *tuiFakeProvider) string {
	var out bytes.Buffer
	require.NoError(t, writeCapacity(&out, capacityReport(newBoxClient(f))))
	return out.String()
}

// A dead microVM holds no memory, so it must not count against what the
// machine still has room for.
func TestCapacityCountsTheLiveBoxes(t *testing.T) {
	onMachine(t)
	out := capacityText(t, &tuiFakeProvider{vms: []cloud.Vm{
		{Name: "a", Status: "running", Type: "2vcpu-8192mb", Provider: "fc"},
		{Name: "gone", Status: "dead", Type: "2vcpu-8192mb", Provider: "fc"},
	}})
	assert.Regexp(t, `At once\s+4 with nothing else running`, out)
	assert.Regexp(t, `Right now\s+3 more`, out)
	assert.Regexp(t, `16 GiB\s+2 in all, 1 more now`, out)
	assert.Regexp(t, `Memory given\s+8 GiB of 32 GiB`, out)
	assert.NotContains(t, out, "gone")
}

// Not knowing what runs must not read as nothing running.
func TestCapacityWhenTheListingFails(t *testing.T) {
	onMachine(t)
	out := capacityText(t, &tuiFakeProvider{listErr: errors.New("permission denied")})
	assert.Regexp(t, `Right now\s+unknown, listing boxes failed: permission denied`, out)
	assert.NotContains(t, out, "more now")
	assert.NotContains(t, out, "RUNNING BOXES")
	assert.Contains(t, out, "box-host")
}

// A cloud's VMs take nothing from this machine.
func TestCapacityOnACloudProvider(t *testing.T) {
	onMachine(t)
	cloudProvider = "hetzner"
	out := capacityText(t, tuiFixture())
	assert.Regexp(t, `Right now\s+4 more`, out)
	assert.Contains(t, out, "hetzner makes boxes elsewhere")
	assert.NotContains(t, out, "RUNNING BOXES")
}

func TestTUICapacityView(t *testing.T) {
	onMachine(t)
	m := listed(t, tuiFixture(), 140, 40)
	cloudProvider = "fc"
	m, _ = press(t, m, ":")
	m = typeIn(t, m, "capacity")
	m, cmd := press(t, m, "enter")
	m = deliver(t, m, cmd)
	assert.Equal(t, capacityView, m.top().view)
	assert.Contains(t, m.View(), "PARALLEL AGENTS")
	assert.Contains(t, m.View(), "box-host")
}
