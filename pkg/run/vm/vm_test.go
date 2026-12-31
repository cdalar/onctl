package vm

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/viper"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/cdalar/onctl/pkg/run"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeVMProvider is a provider with the VMs it lists, recording what's
// done to them; what Boxes doesn't call panics (the nil interface).
type fakeVMProvider struct {
	cloud.CloudProviderInterface
	vms      []cloud.Vm
	calls    []string
	deployed cloud.Vm
}

func (f *fakeVMProvider) List() (cloud.VmList, error)       { return cloud.VmList{List: f.vms}, nil }
func (f *fakeVMProvider) ListPaused() (cloud.VmList, error) { return cloud.VmList{}, nil }
func (f *fakeVMProvider) CreateSSHKey(string) (string, error) {
	f.calls = append(f.calls, "sshkey")
	return "key-1", nil
}
func (f *fakeVMProvider) Deploy(v cloud.Vm) (cloud.Vm, error) {
	f.calls = append(f.calls, "deploy "+v.Name)
	f.deployed = v
	return v, nil
}
func (f *fakeVMProvider) Resume(v cloud.Vm) (cloud.Vm, error) {
	f.calls = append(f.calls, "resume "+v.Name+" key="+v.SSHKeyID)
	return cloud.Vm{Name: v.Name, IP: "10.0.0.9"}, nil
}

func vmBoxes(id string, vms ...cloud.Vm) (*Boxes, *fakeVMProvider) {
	fake := &fakeVMProvider{vms: vms}
	return &Boxes{Client: box.Wrap(id, fake), PublicKey: "/dev/null"}, fake
}

// A stopped VM that List returns (ac, aws) has no address: Open must
// resume it, not hand it back as is and fail to ssh (seen with a paused
// ac box: "claude-onctl has no address to ssh to").
func TestBoxesResumesAStoppedVMFromList(t *testing.T) {
	v, fake := vmBoxes("ac", cloud.Vm{Name: "claude-onctl", Status: "stopped", Provider: "ac"})
	vm, created, err := v.ensure(context.Background(), "claude-onctl", run.BoxSpec{}, false)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, "10.0.0.9", vm.IP, "the resumed VM's address, not the stopped record's")
	assert.Equal(t, []string{"sshkey", "resume claude-onctl key=key-1"}, fake.calls)
}

func TestBoxesUsesARunningVMAsIs(t *testing.T) {
	v, fake := vmBoxes("ac", cloud.Vm{Name: "claude-onctl", Status: "running", IP: "192.168.65.4", Provider: "ac"})
	vm, created, err := v.ensure(context.Background(), "claude-onctl", run.BoxSpec{}, false)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, "192.168.65.4", vm.IP)
	assert.Empty(t, fake.calls, "a running VM is used as is")
}

// A dead fc microVM (its firecracker process gone, e.g. after a host
// reboot) can't be used or resumed: a new one is made in its place, as
// onctl create does, rather than the name being refused as taken.
func TestBoxesRecreatesADeadMicroVM(t *testing.T) {
	withHostOS(t, "linux")
	v, fake := vmBoxes("fc", cloud.Vm{Name: "claude-onctl", Status: "dead", Provider: "fc"})
	_, created, err := v.ensure(context.Background(), "claude-onctl", run.BoxSpec{}, true)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, []string{"sshkey", "deploy claude-onctl"}, fake.calls)
}

// A VM that isn't there is run.ErrNoBox without create, so the CLI can say
// how to start one; nothing is made.
func TestBoxesMissingIsErrNoBox(t *testing.T) {
	v, fake := vmBoxes("hetzner")
	_, _, err := v.ensure(context.Background(), "claude-onctl", run.BoxSpec{}, false)
	assert.ErrorIs(t, err, run.ErrNoBox)
	assert.Equal(t, []string{"sshkey"}, fake.calls)
}

// A stopped openshell sandbox is listed with status "paused": Open must
// resume it, not hand back a box that has no running sandbox behind it.
func TestBoxesResumesAPausedSandbox(t *testing.T) {
	v, fake := vmBoxes("openshell", cloud.Vm{Name: "claude-onctl", Status: "paused", Provider: "openshell"})
	vm, created, err := v.ensure(context.Background(), "claude-onctl", run.BoxSpec{}, false)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, "10.0.0.9", vm.IP)
	assert.Equal(t, []string{"sshkey", "resume claude-onctl key=key-1"}, fake.calls)
}

// gcp's Deploy reads its machine type from gcp.type, so a size asked for
// has to land there or the box gets the default size.
func TestBoxesSizeOnGCPGoesToItsConfigKey(t *testing.T) {
	t.Cleanup(viper.Reset)
	v, fake := vmBoxes("gcp")
	_, created, err := v.ensure(context.Background(), "claude-onctl", run.BoxSpec{Size: "e2-standard-4"}, true)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, "e2-standard-4", viper.GetString("gcp.type"))
	assert.Equal(t, []string{"sshkey", "deploy claude-onctl"}, fake.calls)
}

// gcp always deploys its own image: an image asked for must fail before
// anything is made, not be dropped silently.
func TestBoxesImageOnGCPIsUnsupported(t *testing.T) {
	t.Cleanup(viper.Reset)
	v, fake := vmBoxes("gcp")
	_, _, err := v.ensure(context.Background(), "claude-onctl", run.BoxSpec{Image: "ubuntu-24.04"}, true)
	assert.ErrorIs(t, err, box.ErrUnsupported)
	assert.ErrorContains(t, err, "ubuntu-24.04")
	assert.NotContains(t, fake.calls, "deploy claude-onctl")
}

// The egress proxy policy reaches the provider with the VM it's for.
func TestBoxesCreatesWithEgressProxy(t *testing.T) {
	withHostOS(t, "linux")
	v, fake := vmBoxes("fc")
	spec := run.BoxSpec{EgressProxy: true,
		EgressAllow:   []map[string]any{{"host": "api.anthropic.com"}},
		EgressSecrets: map[string]string{"anthropic": "sk"}}
	_, created, err := v.ensure(context.Background(), "claude-onctl", spec, true)
	require.NoError(t, err)
	assert.True(t, created)
	assert.True(t, fake.deployed.EgressProxy)
	assert.EqualValues(t, 16<<10, fake.deployed.MinDiskMiB, "an agent box gets room to build in")
	assert.Equal(t, spec.EgressAllow, fake.deployed.EgressAllow)
	assert.Equal(t, spec.EgressSecrets, fake.deployed.EgressSecrets)
}

// A run that asks for the proxy must not land on a VM made without it,
// running or paused: Claude would have open egress.
func TestBoxesRefusesUnconfinedVMForEgressProxy(t *testing.T) {
	for _, status := range []string{"running", "paused"} {
		v, fake := vmBoxes("openshell", cloud.Vm{Name: "claude-onctl", Status: status, IP: "10.0.0.9", Provider: "openshell"})
		_, _, err := v.ensure(context.Background(), "claude-onctl", run.BoxSpec{EgressProxy: true}, true)
		require.ErrorContains(t, err, "without the egress proxy", status)
		assert.NotContains(t, fake.calls, "resume claude-onctl key=key-1", status)

		v, _ = vmBoxes("openshell", cloud.Vm{Name: "claude-onctl", Status: status, IP: "10.0.0.9", Provider: "openshell", EgressProxy: true})
		_, _, err = v.ensure(context.Background(), "claude-onctl", run.BoxSpec{EgressProxy: true}, true)
		require.NoError(t, err, status)
	}
}

// fc needs KVM: on a Mac a box isn't made on it at all -- the reason
// comes back before Create, not mkdir /opt/fc/vms/...: permission denied
// from partway through.
func TestBoxesWontCreateFCOffLinux(t *testing.T) {
	withHostOS(t, "darwin")
	v, fake := vmBoxes("fc")
	_, _, err := v.ensure(context.Background(), "claude-onctl", run.BoxSpec{}, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Linux")
	assert.NotContains(t, fake.calls, "deploy claude-onctl")
}

func withHostOS(t *testing.T, name string) {
	prev := hostOS
	hostOS = name
	t.Cleanup(func() { hostOS = prev })
}

type restartableProvider struct{ *fakeVMProvider }

func (f restartableProvider) Restart(v cloud.Vm, _ cloud.RestartOptions) (cloud.Vm, error) {
	f.calls = append(f.calls, "restart "+v.Name)
	return cloud.Vm{Name: v.Name, IP: "10.0.0.9"}, nil
}

// Continuing a session on a dead VM boots it from its own disk, where the
// conversation is. Where the provider can't, it fails: making a new one in
// its place, as a new run does, would delete that disk.
func TestBoxesRestartKeepsADeadVMsDisk(t *testing.T) {
	withHostOS(t, "linux")
	dead := cloud.Vm{Name: "claude-onctl", Status: "dead", Provider: "fc"}
	_, fake := vmBoxes("fc", dead)
	v := &Boxes{Client: box.Wrap("fc", restartableProvider{fake}), PublicKey: "/dev/null"}
	vm, created, err := v.ensure(context.Background(), "claude-onctl", run.BoxSpec{Restart: true}, false)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, "10.0.0.9", vm.IP)
	assert.Equal(t, []string{"restart claude-onctl"}, fake.calls)

	v, fake = vmBoxes("ch", cloud.Vm{Name: "claude-onctl", Status: "dead", Provider: "ch"})
	_, _, err = v.ensure(context.Background(), "claude-onctl", run.BoxSpec{Restart: true}, true)
	assert.ErrorContains(t, err, "can't start it again")
	assert.Empty(t, fake.calls)
}

// A VM resumed from its memory has the clock it was paused with. It's set
// when it's off, and left alone when it isn't: a step back, however small,
// upsets what runs there.
func TestClockScript(t *testing.T) {
	bin, set := t.TempDir(), filepath.Join(t.TempDir(), "set")
	fake := "#!/bin/sh\n[ \"$1\" = +%s ] && { echo $BOX_NOW; exit; }\necho \"$*\" >" + set + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "date"), []byte(fake), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	for _, tc := range []struct{ box, want string }{
		{"1000000", "-s @1086400\n"}, // paused for a day
		{"1086398", ""},
		{"1086402", ""},
		{"1090000", "-s @1086400\n"},
	} {
		_ = os.Remove(set)
		t.Setenv("BOX_NOW", tc.box)
		require.NoError(t, exec.Command("sh", "-c", clockScript(time.Unix(1086400, 0))).Run())
		got, _ := os.ReadFile(set)
		assert.Equal(t, tc.want, string(got), tc.box)
	}
}
