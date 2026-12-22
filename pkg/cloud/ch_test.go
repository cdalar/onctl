package cloud

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeCHProcess is a test double for CHProcess.
type fakeCHProcess struct {
	pid        int
	startCalls int
	startErr   error
	stopCalls  []int
	running    map[int]bool
	notOwned   map[int]bool
	// lastCfg is the CHVMConfig passed to the most recent Start call.
	lastCfg CHVMConfig
	// snapshotErr and restoreErr fail Snapshot and Restore; restored is
	// what the last Restore found in the snapshot.
	snapshotErr, restoreErr error
	restored                string
}

func (f *fakeCHProcess) Snapshot(_, dir string) error {
	if f.snapshotErr != nil {
		return f.snapshotErr
	}
	return os.WriteFile(filepath.Join(dir, "memory-ranges"), []byte("memory"), 0o600)
}

func (f *fakeCHProcess) Restore(_, dir, _ string) (int, error) {
	if f.restoreErr != nil {
		return 0, f.restoreErr
	}
	data, err := os.ReadFile(filepath.Join(dir, "memory-ranges"))
	if err != nil {
		return 0, err
	}
	f.restored = string(data)
	f.running[f.pid] = true
	return f.pid, nil
}

func (f *fakeCHProcess) Start(_ string, cfg CHVMConfig, _ string) (int, error) {
	f.startCalls++
	f.lastCfg = cfg
	if f.startErr != nil {
		return 0, f.startErr
	}
	if f.running == nil {
		f.running = map[int]bool{}
	}
	f.running[f.pid] = true
	return f.pid, nil
}

func (f *fakeCHProcess) Stop(pid int) error {
	f.stopCalls = append(f.stopCalls, pid)
	delete(f.running, pid)
	return nil
}

func (f *fakeCHProcess) IsRunning(pid int) bool {
	return f.running[pid]
}

func (f *fakeCHProcess) Owns(pid int, _ string) bool {
	return !f.notOwned[pid]
}

// newTestCHProvider reuses fakeNetworkManager and fakeRootfsPreparer from
// fc_test.go: both are generic (NetworkManager/RootfsPreparer have nothing
// Firecracker-specific about them), so there is no need for ch-specific
// duplicates.
func newTestCHProvider(t *testing.T) (ProviderCH, *fakeCHProcess, *fakeNetworkManager, *fakeRootfsPreparer) {
	t.Helper()
	proc := &fakeCHProcess{pid: 12345}
	net := &fakeNetworkManager{}
	rootfs := &fakeRootfsPreparer{}
	p := ProviderCH{
		Config: CHConfig{
			KernelImage: "/images/vmlinux",
			RootfsImage: "/images/rootfs.ext4",
			VCPUCount:   1,
			MemSizeMib:  512,
			Bridge:      "chbr0",
			CIDR:        "172.17.0.1/24",
			Username:    "root",
			StateDir:    t.TempDir(),
		},
		Process: proc,
		Net:     net,
		Rootfs:  rootfs,
	}
	return p, proc, net, rootfs
}

func TestParseCHType(t *testing.T) {
	tests := []struct {
		in       string
		wantVCPU int64
		wantMem  int64
	}{
		{"", 1, 512},
		{"2vcpu-1024mb", 2, 1024},
		{"4VCPU-2048MB", 4, 2048},
		{"garbage", 1, 512},
		{"0vcpu-512mb", 1, 512},
	}
	for _, tt := range tests {
		vcpu, mem := parseCHType(tt.in, 1, 512)
		assert.Equal(t, tt.wantVCPU, vcpu, "vcpu for %q", tt.in)
		assert.Equal(t, tt.wantMem, mem, "mem for %q", tt.in)
	}
}

func TestCHTapName(t *testing.T) {
	name := chTapName("my-test-vm")
	assert.LessOrEqual(t, len(name), 15)
	assert.True(t, strings.HasPrefix(name, "ch"))
	assert.Equal(t, name, chTapName("my-test-vm"))
	assert.NotEqual(t, name, chTapName("other-vm"))
}

func TestCHMAC(t *testing.T) {
	mac := chMAC("my-test-vm")
	// Lowercase throughout, not just valid hex: dnsmasq's --dhcp-hostsfile
	// reservation matching is case-sensitive against the lowercase MAC a
	// DHCP client actually sends (see chMAC's doc comment).
	assert.Regexp(t, `^02:c4:[0-9a-f]{2}:[0-9a-f]{2}:[0-9a-f]{2}:[0-9a-f]{2}$`, mac)
	assert.Equal(t, mac, chMAC("my-test-vm"))
	// Regression check for a bug caught in review: every octet must be
	// valid hex, or Cloud Hypervisor rejects the vm.create payload outright.
	_, err := net.ParseMAC(mac)
	assert.NoError(t, err)
}

func TestProviderCH_Deploy(t *testing.T) {
	p, proc, netMgr, rootfs := newTestCHProvider(t)
	pubKeyFile := writeTestPublicKey(t)

	vm, err := p.Deploy(Vm{Name: "test-vm", SSHKeyID: pubKeyFile})
	require.NoError(t, err)

	assert.Equal(t, "ch", vm.Provider)
	assert.Equal(t, "test-vm", vm.Name)
	assert.Equal(t, "running", vm.Status)
	assert.Equal(t, "1vcpu-512mb", vm.Type)
	assert.Equal(t, "172.17.0.2", vm.IP)
	assert.Equal(t, 1, proc.startCalls)
	assert.Equal(t, []string{"chbr0"}, netMgr.bridges)
	assert.Equal(t, []string{chTapName("test-vm")}, netMgr.taps)
	assert.Equal(t, []string{"chbr0|172.17.0.2"}, netMgr.forgotten)
	assert.Len(t, rootfs.calls, 1)
	assert.Equal(t, []string{"test-vm"}, rootfs.hostnames)

	meta, err := loadCHMetadata(p.metadataPath("test-vm"))
	require.NoError(t, err)
	assert.Equal(t, 12345, meta.PID)
	assert.Equal(t, "172.17.0.2", meta.IPAddress)
	assert.Equal(t, chStatusRunning, meta.Status)
	assert.Equal(t, "/images/rootfs.ext4", meta.BaseImagePath)
	assert.Equal(t, "/images/rootfs.ext4", vm.BaseImage)
}

func TestProviderCH_Deploy_CustomType(t *testing.T) {
	p, _, _, _ := newTestCHProvider(t)
	vm, err := p.Deploy(Vm{Name: "big-vm", Type: "2vcpu-1024mb"})
	require.NoError(t, err)
	assert.Equal(t, "2vcpu-1024mb", vm.Type)
}

func TestProviderCH_Deploy_Idempotent(t *testing.T) {
	p, proc, _, _ := newTestCHProvider(t)

	_, err := p.Deploy(Vm{Name: "test-vm"})
	require.NoError(t, err)
	assert.Equal(t, 1, proc.startCalls)

	vm2, err := p.Deploy(Vm{Name: "test-vm"})
	require.NoError(t, err)
	assert.Equal(t, "test-vm", vm2.Name)
	assert.Equal(t, 1, proc.startCalls)
}

func TestProviderCH_Deploy_MissingImages(t *testing.T) {
	p, _, _, _ := newTestCHProvider(t)
	p.Config.KernelImage = ""
	_, err := p.Deploy(Vm{Name: "test-vm"})
	assert.Error(t, err)
}

func TestProviderCH_Deploy_StartFailureCleansUp(t *testing.T) {
	p, proc, netMgr, _ := newTestCHProvider(t)
	proc.startErr = errors.New("boom")

	_, err := p.Deploy(Vm{Name: "test-vm"})
	assert.Error(t, err)
	assert.Contains(t, netMgr.deleted, chTapName("test-vm"))

	_, statErr := os.Stat(p.vmDir("test-vm"))
	assert.True(t, os.IsNotExist(statErr))
}

// TestProviderCH_List_ReconcilesDeadProcess verifies that List() does not
// keep reporting a microVM as running once its cloud-hypervisor process is
// gone out-of-band (e.g. the host rebooted).
func TestProviderCH_List_ReconcilesDeadProcess(t *testing.T) {
	p, proc, _, _ := newTestCHProvider(t)
	_, err := p.Deploy(Vm{Name: "test-vm"})
	require.NoError(t, err)

	running, err := p.List()
	require.NoError(t, err)
	require.Len(t, running.List, 1)
	assert.Equal(t, chStatusRunning, running.List[0].Status)

	// Simulate a host reboot: the cloud-hypervisor process is gone.
	proc.running = map[int]bool{}

	running, err = p.List()
	require.NoError(t, err)
	require.Len(t, running.List, 1, "a dead microVM is still surfaced, just with an honest status")
	assert.Equal(t, chStatusDead, running.List[0].Status)

	meta, err := loadCHMetadata(p.metadataPath("test-vm"))
	require.NoError(t, err)
	assert.Equal(t, chStatusDead, meta.Status, "status should self-heal on disk")
}

// TestProviderCH_Deploy_RecreatesStaleRecord verifies that Deploy() does not
// silently no-op when a same-named microVM's record exists but its process
// is dead — it should clean up the stale state and boot a fresh microVM.
func TestProviderCH_Deploy_RecreatesStaleRecord(t *testing.T) {
	p, proc, netMgr, _ := newTestCHProvider(t)
	_, err := p.Deploy(Vm{Name: "test-vm"})
	require.NoError(t, err)
	assert.Equal(t, 1, proc.startCalls)

	proc.running = map[int]bool{}

	vm, err := p.Deploy(Vm{Name: "test-vm"})
	require.NoError(t, err)
	assert.Equal(t, 2, proc.startCalls, "Deploy should recreate a stale microVM instead of no-op'ing")
	assert.Equal(t, chStatusRunning, vm.Status)
	assert.Contains(t, netMgr.deleted, chTapName("test-vm"), "the stale tap device should be cleaned up")
}

func TestProviderCH_GetByName_ReconcilesDeadProcess(t *testing.T) {
	p, proc, _, _ := newTestCHProvider(t)
	_, err := p.Deploy(Vm{Name: "test-vm"})
	require.NoError(t, err)

	proc.running = map[int]bool{}

	vm, err := p.GetByName("test-vm")
	require.NoError(t, err)
	assert.Equal(t, chStatusDead, vm.Status)
}

// TestProviderCH_List_MarksSSHReadyWhenReachable is a regression test for
// the "which buttons should the dashboard show" gap: Status alone only
// means "the cloud-hypervisor process is alive," not "the guest actually
// finished booting" (chStatusRunning is set at Deploy time, well before a
// Windows guest's cloudbase-init run finishes) -- List() must also
// TCP-probe and report SSHReady so a consumer like boxctl-vms can tell
// the two apart.
func TestProviderCH_List_MarksSSHReadyWhenReachable(t *testing.T) {
	p, _, _, _ := newTestCHProvider(t)
	_, err := p.Deploy(Vm{Name: "test-vm"})
	require.NoError(t, err)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	host, port, err := net.SplitHostPort(ln.Addr().String())
	require.NoError(t, err)

	// Simulate the VM's real, DHCP/static-assigned IP landing on our fake
	// listener -- List() has no way to know this address is "special", it
	// just probes whatever IPAddress metadata.json already has.
	vm, err := loadCHMetadata(p.metadataPath("test-vm"))
	require.NoError(t, err)
	vm.IPAddress = host
	var portNum int
	_, err = fmt.Sscanf(port, "%d", &portNum)
	require.NoError(t, err)
	vm.SSHPort = portNum
	require.NoError(t, saveCHMetadata(p.metadataPath("test-vm"), vm))

	list, err := p.List()
	require.NoError(t, err)
	require.Len(t, list.List, 1)
	assert.True(t, list.List[0].SSHReady, "List() must report SSHReady once the port is reachable")

	// Must also have persisted, not just been reflected in this one call's
	// return value -- a later List() shouldn't need to re-probe (and
	// couldn't tell the difference if it silently didn't persist).
	reloaded, err := loadCHMetadata(p.metadataPath("test-vm"))
	require.NoError(t, err)
	assert.True(t, reloaded.SSHReady)
}

// TestProviderCH_List_SSHReadyFalseUntilReachable checks the negative
// case: a freshly deployed VM (fake test harness never assigns a real,
// reachable IP) is reported not-ready rather than defaulting to ready --
// the whole point is to distinguish "still booting" from "actually up",
// so a false positive here would defeat it.
func TestProviderCH_List_SSHReadyFalseUntilReachable(t *testing.T) {
	p, _, _, _ := newTestCHProvider(t)
	_, err := p.Deploy(Vm{Name: "test-vm"})
	require.NoError(t, err)

	list, err := p.List()
	require.NoError(t, err)
	require.Len(t, list.List, 1)
	assert.False(t, list.List[0].SSHReady)
}

func TestProviderCH_GetByName_NotFound(t *testing.T) {
	p, _, _, _ := newTestCHProvider(t)
	vm, err := p.GetByName("nope")
	require.NoError(t, err)
	assert.Equal(t, Vm{}, vm)
}

func TestProviderCH_Destroy(t *testing.T) {
	p, proc, netMgr, _ := newTestCHProvider(t)
	_, err := p.Deploy(Vm{Name: "test-vm"})
	require.NoError(t, err)

	require.NoError(t, p.Destroy(Vm{Name: "test-vm"}))
	assert.Contains(t, proc.stopCalls, 12345)
	assert.Contains(t, netMgr.deleted, chTapName("test-vm"))

	_, statErr := os.Stat(p.vmDir("test-vm"))
	assert.True(t, os.IsNotExist(statErr))
}

// TestProviderCH_Destroy_StalePID verifies that Destroy does not signal a
// running process whose PID was persisted for this microVM but no longer
// belongs to it (e.g. reused after a host reboot).
func TestProviderCH_Destroy_StalePID(t *testing.T) {
	p, proc, netMgr, _ := newTestCHProvider(t)
	_, err := p.Deploy(Vm{Name: "test-vm"})
	require.NoError(t, err)
	proc.notOwned = map[int]bool{12345: true}

	require.NoError(t, p.Destroy(Vm{Name: "test-vm"}))
	assert.NotContains(t, proc.stopCalls, 12345)
	assert.Contains(t, netMgr.deleted, chTapName("test-vm"))

	_, statErr := os.Stat(p.vmDir("test-vm"))
	assert.True(t, os.IsNotExist(statErr))
}

func TestProviderCH_Destroy_NotFound(t *testing.T) {
	p, _, _, _ := newTestCHProvider(t)
	assert.Error(t, p.Destroy(Vm{Name: "nope"}))
}

// A paused microVM has no process, which is what a dead one looks like: it
// must stay paused, or the next create takes its disk and snapshot away as
// a stale record's.
func TestProviderCH_PauseResume(t *testing.T) {
	p, proc, net, _ := newTestCHProvider(t)
	created, err := p.Deploy(Vm{Name: "vm"})
	require.NoError(t, err)
	tap := net.taps[0]

	require.NoError(t, p.Pause(Vm{Name: "vm"}, false))
	assert.Equal(t, []int{12345}, proc.stopCalls, "it takes no CPU or memory any more")
	assert.Equal(t, []string{tap}, net.deleted)
	running, err := p.List()
	require.NoError(t, err)
	assert.Empty(t, running.List)
	paused, err := p.ListPaused()
	require.NoError(t, err)
	require.Len(t, paused.List, 1)
	assert.Equal(t, "paused", paused.List[0].Status)
	require.NoError(t, p.Pause(Vm{Name: "vm"}, false), "paused already")
	again, err := p.Deploy(Vm{Name: "vm"})
	require.NoError(t, err)
	assert.Equal(t, "paused", again.Status)
	assert.Equal(t, 1, proc.startCalls, "not made anew")
	other, err := p.Deploy(Vm{Name: "other"})
	require.NoError(t, err)
	assert.NotEqual(t, created.IP, other.IP, "its address is kept for it")
	require.NoError(t, p.Destroy(Vm{Name: "other"}))

	vm, err := p.Resume(Vm{Name: "vm"})
	require.NoError(t, err)
	assert.Equal(t, "running", vm.Status)
	assert.Equal(t, created.IP, vm.IP)
	assert.Equal(t, "memory", proc.restored)
	assert.Equal(t, tap, net.taps[len(net.taps)-1], "the snapshot names the tap device")
	assert.NoDirExists(t, p.snapshotDir("vm"), "as big as its memory, and stale from now on")
	_, err = p.Resume(Vm{Name: "vm"})
	require.NoError(t, err, "running already")
}

// A pause or resume that fails loses nothing: the microVM runs on, or stays
// paused with its snapshot, to try again.
func TestProviderCH_PauseResumeFails(t *testing.T) {
	p, proc, net, _ := newTestCHProvider(t)
	_, err := p.Deploy(Vm{Name: "vm"})
	require.NoError(t, err)
	proc.snapshotErr = errors.New("disk full")
	require.ErrorContains(t, p.Pause(Vm{Name: "vm"}, false), "disk full")
	assert.Empty(t, proc.stopCalls)
	assert.NoDirExists(t, p.snapshotDir("vm"))
	vm, err := p.GetByName("vm")
	require.NoError(t, err)
	assert.Equal(t, "running", vm.Status)

	proc.snapshotErr, proc.restoreErr = nil, errors.New("no memory")
	require.NoError(t, p.Pause(Vm{Name: "vm"}, false))
	_, err = p.Resume(Vm{Name: "vm"})
	require.ErrorContains(t, err, "no memory")
	assert.Len(t, net.deleted, 2, "the pause's, and the one made for the resume")
	proc.restoreErr = nil
	_, err = p.Resume(Vm{Name: "vm"})
	require.NoError(t, err)

	proc.running = map[int]bool{}
	assert.ErrorContains(t, p.Pause(Vm{Name: "vm"}, false), "not running", "nothing to snapshot of a dead one")
	assert.Error(t, p.Pause(Vm{Name: "nope"}, false))
	_, err = p.Resume(Vm{Name: "nope"})
	assert.Error(t, err)
}

func TestProviderCH_CreateSSHKey(t *testing.T) {
	p, _, _, _ := newTestCHProvider(t)
	keyFile := writeTestPublicKey(t)

	keyID, err := p.CreateSSHKey(keyFile)
	require.NoError(t, err)
	assert.True(t, filepath.IsAbs(keyID))
}

func TestProviderCH_CreateSSHKey_Invalid(t *testing.T) {
	p, _, _, _ := newTestCHProvider(t)
	keyFile := filepath.Join(t.TempDir(), "bad.pub")
	require.NoError(t, os.WriteFile(keyFile, []byte("not a key"), 0644))

	_, err := p.CreateSSHKey(keyFile)
	assert.Error(t, err)
}

// fakeWindowsGuestPreparer is a test double for WindowsGuestPreparer.
type fakeWindowsGuestPreparer struct {
	diskCalls int
	isoCalls  int
	hostnames []string
}

func (f *fakeWindowsGuestPreparer) PrepareDisk(_, destPath string) error {
	f.diskCalls++
	return os.WriteFile(destPath, []byte("fake-disk"), 0600)
}

func (f *fakeWindowsGuestPreparer) BuildSeedISO(destPath, hostname, _, _ string) error {
	f.isoCalls++
	f.hostnames = append(f.hostnames, hostname)
	return os.WriteFile(destPath, []byte("fake-seed"), 0600)
}

// fakeDHCPManager is a test double for DHCPManager.
type fakeDHCPManager struct {
	ensureCalls  []string // bridge names
	reservations map[string]string
	removed      []string
}

func (f *fakeDHCPManager) EnsureDHCP(bridge, _ string) error {
	f.ensureCalls = append(f.ensureCalls, bridge)
	return nil
}

func (f *fakeDHCPManager) AddReservation(mac, ip string) error {
	if f.reservations == nil {
		f.reservations = map[string]string{}
	}
	f.reservations[mac] = ip
	return nil
}

func (f *fakeDHCPManager) RemoveReservation(mac string) error {
	f.removed = append(f.removed, mac)
	delete(f.reservations, mac)
	return nil
}

// newTestCHProviderWindows is newTestCHProvider's counterpart for the
// ch.os=windows path.
func newTestCHProviderWindows(t *testing.T) (ProviderCH, *fakeCHProcess, *fakeNetworkManager, *fakeWindowsGuestPreparer, *fakeDHCPManager) {
	t.Helper()
	proc := &fakeCHProcess{pid: 12345}
	net := &fakeNetworkManager{}
	winGuest := &fakeWindowsGuestPreparer{}
	dhcp := &fakeDHCPManager{}
	p := ProviderCH{
		Config: CHConfig{
			KernelImage: "/images/CLOUDHV.fd",
			RootfsImage: "/images/windows.raw",
			VCPUCount:   2,
			MemSizeMib:  4096,
			Bridge:      "chbr0",
			CIDR:        "172.17.0.1/24",
			Username:    "Administrator",
			StateDir:    t.TempDir(),
			OS:          chOSWindows,
		},
		Process:      proc,
		Net:          net,
		WindowsGuest: winGuest,
		DHCP:         dhcp,
	}
	return p, proc, net, winGuest, dhcp
}

// A VM's own OS wins over ch.os: a host can boot a Windows box without
// every box on it being Windows.
func TestProviderCH_Deploy_PerVMWindows(t *testing.T) {
	p, proc, _, winGuest, _ := newTestCHProviderWindows(t)
	p.Config.OS = ""

	_, err := p.Deploy(Vm{Name: "win-vm", SSHKeyID: writeTestPublicKey(t), OS: chOSWindows})
	require.NoError(t, err)
	assert.True(t, proc.lastCfg.Firmware, "booted as Windows")
	assert.Equal(t, 1, winGuest.diskCalls)
	meta, err := loadCHMetadata(p.metadataPath("win-vm"))
	require.NoError(t, err)
	assert.Equal(t, chOSWindows, meta.OS)
}

// TestProviderCH_Deploy_Windows verifies the ch.os=windows boot path: no
// Linux kernel cmdline is generated, CHVMConfig.Firmware/KvmHyperv are set,
// a seed ISO is built and attached, and the guest's DHCP reservation is
// added instead of a static ip= kernel argument.
func TestProviderCH_Deploy_Windows(t *testing.T) {
	p, proc, netMgr, winGuest, dhcp := newTestCHProviderWindows(t)
	pubKeyFile := writeTestPublicKey(t)

	vm, err := p.Deploy(Vm{Name: "win-vm", SSHKeyID: pubKeyFile})
	require.NoError(t, err)

	assert.Equal(t, "running", vm.Status)
	assert.Equal(t, 1, proc.startCalls)
	assert.True(t, proc.lastCfg.Firmware, "windows guests must boot via UEFI firmware, not a direct kernel")
	assert.True(t, proc.lastCfg.KvmHyperv, "windows guests require Hyper-V enlightenments")
	assert.Empty(t, proc.lastCfg.KernelArgs, "windows has no Linux kernel cmdline to parse")
	assert.Equal(t, "/images/CLOUDHV.fd", proc.lastCfg.KernelImage, "reinterpreted as the firmware path")
	assert.NotEmpty(t, proc.lastCfg.SeedDiskPath)

	assert.Equal(t, 1, winGuest.diskCalls)
	assert.Equal(t, 1, winGuest.isoCalls)
	assert.Equal(t, []string{"win-vm"}, winGuest.hostnames)

	assert.Equal(t, []string{"chbr0"}, dhcp.ensureCalls)
	mac := chMAC("win-vm")
	assert.Equal(t, "172.17.0.2", dhcp.reservations[mac])

	assert.Equal(t, []string{"chbr0"}, netMgr.bridges)

	meta, err := loadCHMetadata(p.metadataPath("win-vm"))
	require.NoError(t, err)
	assert.Equal(t, chOSWindows, meta.OS)
	assert.NotEmpty(t, meta.SeedDiskPath)
}

// TestProviderCH_Destroy_Windows verifies Destroy removes the guest's DHCP
// reservation on top of the usual tap/state cleanup.
func TestProviderCH_Destroy_Windows(t *testing.T) {
	p, _, _, _, dhcp := newTestCHProviderWindows(t)
	_, err := p.Deploy(Vm{Name: "win-vm"})
	require.NoError(t, err)

	require.NoError(t, p.Destroy(Vm{Name: "win-vm"}))
	assert.Contains(t, dhcp.removed, chMAC("win-vm"))
}
