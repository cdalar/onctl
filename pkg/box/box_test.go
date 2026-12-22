package box_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os/exec"
	"strings"
	"testing"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeProvider is an in-memory provider: Deploy adds a VM, Destroy
// removes it, so a test drives the package the way a caller would and
// checks what the provider ends up with.
type fakeProvider struct {
	vms       []cloud.Vm
	paused    []cloud.Vm
	listErr   error
	deployed  []cloud.Vm
	destroyed []string
	calls     []string
}

func (f *fakeProvider) Deploy(v cloud.Vm) (cloud.Vm, error) {
	v.IP = "10.0.0.2"
	v.Status = "running"
	f.vms = append(f.vms, v)
	f.deployed = append(f.deployed, v)
	return v, nil
}

func (f *fakeProvider) Destroy(v cloud.Vm) error {
	f.destroyed = append(f.destroyed, v.Name)
	kept := f.vms[:0]
	for _, vm := range f.vms {
		if vm.Name != v.Name {
			kept = append(kept, vm)
		}
	}
	f.vms = kept
	return nil
}

func (f *fakeProvider) Pause(v cloud.Vm, hot bool) error {
	f.calls = append(f.calls, "pause "+v.Name)
	if hot {
		f.calls[len(f.calls)-1] += " hot"
	}
	return nil
}

func (f *fakeProvider) Resume(v cloud.Vm) (cloud.Vm, error) {
	f.calls = append(f.calls, "resume "+v.Name+" key="+v.SSHKeyID)
	return cloud.Vm{Name: v.Name, IP: "10.0.0.9"}, nil
}

func (f *fakeProvider) List() (cloud.VmList, error) {
	return cloud.VmList{List: append([]cloud.Vm{}, f.vms...)}, f.listErr
}

func (f *fakeProvider) ListPaused() (cloud.VmList, error) {
	return cloud.VmList{List: append([]cloud.Vm{}, f.paused...)}, nil
}

func (f *fakeProvider) CreateSSHKey(file string) (string, error) {
	f.calls = append(f.calls, "sshkey "+file)
	return "key-1", nil
}

// SSHInto runs command locally with sh in place of ssh, so tests see a
// real exit status and real output on stdio.
func (f *fakeProvider) SSHInto(name string, port int, key string, command []string, stdio cloud.Stdio) error {
	f.calls = append(f.calls, "ssh "+name)
	if name == "missing" {
		return errors.New("no VM found with name missing")
	}
	if len(command) == 0 {
		return nil
	}
	sh := exec.Command("sh", "-c", strings.Join(command, " "))
	sh.Stdout, sh.Stderr = stdio.Out, stdio.Err
	return sh.Run()
}

func (f *fakeProvider) GetByName(name string) (cloud.Vm, error) {
	for _, vm := range f.vms {
		if vm.Name == name {
			return vm, nil
		}
	}
	return cloud.Vm{}, errors.New("no VM " + name)
}

// snapshotProvider is a provider whose paused VMs are only snapshots
// (Hetzner's), which Destroy can't reach.
type snapshotProvider struct {
	*fakeProvider
	snapshotsDeleted []string
}

func (s *snapshotProvider) DestroySnapshot(name string) error {
	s.snapshotsDeleted = append(s.snapshotsDeleted, name)
	return nil
}

// A caller gets the whole lifecycle through the package: create, see it
// listed, destroy it, and it's gone.
func TestCreateListDestroy(t *testing.T) {
	p := &fakeProvider{}
	c := box.Wrap("fake", p)

	key, err := c.AddSSHKey("/keys/id.pub")
	require.NoError(t, err)
	vm, err := c.Create(cloud.Vm{Name: "web", SSHKeyID: key})
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.2", vm.IP, "Create returns the VM as the provider made it")
	assert.Equal(t, "key-1", p.deployed[0].SSHKeyID, "the key reaches the provider")

	running, paused, err := c.List()
	require.NoError(t, err)
	assert.Equal(t, []string{"web"}, names(running))
	assert.Empty(t, paused.List)

	require.NoError(t, c.Destroy("web"))
	running, _, err = c.List()
	require.NoError(t, err)
	assert.Empty(t, running.List)
}

// Two boxes of one name would leave a caller unable to tell them apart
// (destroy, ssh and pause all go by name), so Create refuses the second.
func TestCreate_RefusesALiveName(t *testing.T) {
	p := &fakeProvider{vms: []cloud.Vm{{Name: "web", Status: "running"}}}
	_, err := box.Wrap("fake", p).Create(cloud.Vm{Name: "web"})
	assert.ErrorIs(t, err, box.ErrExists)
	assert.Empty(t, p.deployed, "nothing is deployed")
}

// A dead fc/ch microVM (its VMM gone after a host reboot) can't be
// started in place; Deploy recreates it, so its name isn't taken.
func TestCreate_RecreatesADeadMicroVM(t *testing.T) {
	for _, id := range []string{"fc", "ch"} {
		p := &fakeProvider{vms: []cloud.Vm{{Name: "web", Provider: id, Status: "dead"}}}
		_, err := box.Wrap(id, p).Create(cloud.Vm{Name: "web"})
		assert.NoError(t, err, id)
		assert.Len(t, p.deployed, 1, id)
	}
}

// A provider that can't list can still deploy; the list failure mustn't
// block a create, as it never did in the CLI.
func TestCreate_ListFailureDoesNotBlock(t *testing.T) {
	p := &fakeProvider{listErr: errors.New("no state dir yet")}
	_, err := box.Wrap("fake", p).Create(cloud.Vm{Name: "web"})
	assert.NoError(t, err)
	assert.Len(t, p.deployed, 1)
}

func TestCreate_NamesAnUnnamedVM(t *testing.T) {
	p := &fakeProvider{}
	vm, err := box.Wrap("fake", p).Create(cloud.Vm{})
	require.NoError(t, err)
	assert.Regexp(t, `^onctl-\w{5}$`, vm.Name)
}

// List splits running from paused for every provider: stopped VMs that
// List returns count as paused, and a snapshot whose server still exists
// (mid pause/resume) isn't shown twice.
func TestList_SplitsRunningAndPaused(t *testing.T) {
	p := &fakeProvider{
		vms:    []cloud.Vm{{Name: "api", Status: "initializing"}, {Name: "db", Status: "stopped"}},
		paused: []cloud.Vm{{Name: "api", Status: "paused"}, {Name: "web", Status: "paused"}},
	}
	running, paused, err := box.Wrap("fake", p).List()
	require.NoError(t, err)
	assert.Equal(t, []string{"api"}, names(running))
	assert.Equal(t, []string{"db", "web"}, names(paused))
}

// A failed List is the caller's to see, along with what did come back:
// "no VMs" and "couldn't list" must not look the same.
func TestList_ReportsFailure(t *testing.T) {
	boom := errors.New("container CLI missing")
	p := &fakeProvider{listErr: boom, paused: []cloud.Vm{{Name: "web", Status: "paused"}}}
	_, paused, err := box.Wrap("fake", p).List()
	assert.ErrorIs(t, err, boom)
	assert.Equal(t, []string{"web"}, names(paused))
}

// A Hetzner paused VM is only a snapshot: Destroy deletes the snapshot,
// not a server (there is none), and a live VM still goes through Destroy.
func TestDestroy_PausedSnapshot(t *testing.T) {
	p := &snapshotProvider{fakeProvider: &fakeProvider{
		vms:    []cloud.Vm{{Name: "api", Status: "running"}},
		paused: []cloud.Vm{{Name: "web", Status: "paused"}},
	}}
	c := box.Wrap("hetzner", p)

	require.NoError(t, c.Destroy("web"))
	assert.Equal(t, []string{"web"}, p.snapshotsDeleted)
	assert.Empty(t, p.destroyed)

	require.NoError(t, c.Destroy("api"))
	assert.Equal(t, []string{"api"}, p.destroyed)
	assert.Equal(t, []string{"web"}, p.snapshotsDeleted)
}

func TestPauseResumeSSH(t *testing.T) {
	p := &fakeProvider{}
	c := box.Wrap("fake", p)
	require.NoError(t, c.Pause("web", true))
	vm, err := c.Resume("web", "key-1")
	require.NoError(t, err)
	assert.Equal(t, "10.0.0.9", vm.IP)
	_, err = c.SSH("web", 22, "/keys/id", nil, cloud.Stdio{})
	require.NoError(t, err)
	assert.Equal(t, []string{"pause web hot", "resume web key=key-1", "ssh web"}, p.calls)
}

// The boxctl host service runs commands on boxes through SSH (e.g. sync)
// and has to report what they printed and whether they failed, without
// the process exiting: so output goes to the caller's writers, a non-zero
// exit is an exit code and not an error, and a VM that isn't there is an
// error.
func TestSSH_CapturesOutputAndExitCode(t *testing.T) {
	c := box.Wrap("fake", &fakeProvider{})
	var out, errOut bytes.Buffer
	code, err := c.SSH("web", 22, "", []string{"echo synced; echo oops >&2; exit 3"}, cloud.Stdio{Out: &out, Err: &errOut})
	require.NoError(t, err)
	assert.Equal(t, 3, code)
	assert.Equal(t, "synced\n", out.String())
	assert.Equal(t, "oops\n", errOut.String())

	code, err = c.SSH("web", 22, "", []string{"true"}, cloud.Stdio{Out: &out})
	require.NoError(t, err)
	assert.Equal(t, 0, code)
}

func TestSSH_MissingVMIsAnError(t *testing.T) {
	c := box.Wrap("fake", &fakeProvider{})
	_, err := c.SSH("missing", 22, "", []string{"true"}, cloud.Stdio{})
	assert.Error(t, err)
}

func TestPausedStatus(t *testing.T) {
	for _, s := range []string{"stopped", "off", "TERMINATED", "VM deallocated", "SHELVED", "SHELVED_OFFLOADED"} {
		assert.True(t, box.PausedStatus(s), s)
	}
	// fc's "dead" is gone for good, not resumable: never paused.
	for _, s := range []string{"running", "paused", "dead", "ACTIVE"} {
		assert.False(t, box.PausedStatus(s), s)
	}
}

// The TUI groups VMs by IsPaused after merging List's two halves, so it
// must put every VM back where List put it, or the TUI offers pause on a
// paused VM and ssh on one that's off. A stopped VM in List counts by the
// provider's declared statuses; one from ListPaused carries "paused".
func TestIsPaused_AgreesWithListsSplit(t *testing.T) {
	inList := map[string][]string{
		"ac":        {"stopped", "running"},
		"aws":       {"stopped", "running"},
		"azure":     {"VM deallocated", "VM running"},
		"boxes":     {"paused", "running"},
		"ch":        {"running", "dead"},
		"fc":        {"running", "dead"},
		"gcp":       {"TERMINATED", "RUNNING"},
		"hetzner":   {"off", "running"},
		"openshell": {"paused", "running"},
		"ovh":       {"SHELVED", "SHELVED_OFFLOADED", "ACTIVE"},
		"static":    {"imported"},
	}
	inListPaused := map[string][]string{
		"ch":      {"paused"},
		"fc":      {"paused"},
		"hetzner": {"paused"},
		"ovh":     {"SHELVED"},
	}
	for _, id := range box.Providers {
		for _, s := range inList[id] {
			_, paused, err := box.Wrap(id, &fakeProvider{vms: []cloud.Vm{{Name: "web", Status: s}}}).List()
			require.NoError(t, err)
			assert.Equal(t, len(paused.List) == 1, box.IsPaused(id, s), "%s List %q", id, s)
		}
		for _, s := range inListPaused[id] {
			assert.True(t, box.IsPaused(id, s), "%s ListPaused %q", id, s)
		}
	}
}

// A status means paused on the provider that declares it, not on every
// provider: fc's "dead" is gone for good, and a stray "stopped" from a
// provider that never stops VMs isn't something to resume.
func TestIsPaused_IsPerProvider(t *testing.T) {
	assert.True(t, box.IsPaused("aws", "stopped"))
	assert.False(t, box.IsPaused("fc", "stopped"))
	assert.False(t, box.IsPaused("fc", "dead"))
	assert.False(t, box.IsPaused("ch", "dead"))
	// An id with no declaration keeps PausedStatus.
	assert.True(t, box.IsPaused("fake", "TERMINATED"))
}

func TestNew_UnknownProvider(t *testing.T) {
	_, err := box.New(box.Options{Provider: "nope"})
	assert.ErrorContains(t, err, `unsupported provider "nope"`)
}

// A caller with no cobra and no onctl.yaml configures the provider
// through Options alone; fc needs no credentials, so it can be built here.
func TestNew_SettingsConfigureTheProvider(t *testing.T) {
	t.Cleanup(func() { viper.Set("fc.binPath", nil) })
	c, err := box.New(box.Options{
		Provider: "fc",
		Settings: map[string]any{"fc.binPath": "/opt/bin/firecracker"},
	})
	require.NoError(t, err)
	assert.Equal(t, "fc", c.ID())
	fc, ok := c.Provider().(*cloud.ProviderFC)
	require.True(t, ok, "got %T", c.Provider())
	assert.Equal(t, "/opt/bin/firecracker", fc.Config.BinPath)
}

// The boxes provider's ssh ProxyCommand runs onctl; a program other
// than onctl must be able to say where onctl is.
func TestNew_OnctlBin(t *testing.T) {
	t.Setenv("ONCTL_BOXES_TOKEN", "tok")
	c, err := box.New(box.Options{Provider: "boxes", OnctlBin: "/usr/local/bin/onctl"})
	require.NoError(t, err)
	bx, ok := c.Provider().(*cloud.ProviderBoxes)
	require.True(t, ok, "got %T", c.Provider())
	assert.Equal(t, "/usr/local/bin/onctl", bx.Config.OnctlBin)
}

func names(l cloud.VmList) []string {
	out := []string{}
	for _, vm := range l.List {
		out = append(out, vm.Name)
	}
	return out
}

// A missing credential must come back from New as an error. The boxctl host
// service builds Clients per request; a provider that exits the process on
// a missing token would take the whole service down with it.
func TestNew_MissingCredentialsIsAnError(t *testing.T) {
	t.Setenv("HCLOUD_TOKEN", "")
	c, err := box.New(box.Options{Provider: "hetzner"})
	require.Error(t, err)
	assert.Nil(t, c)
	assert.Contains(t, err.Error(), "HCLOUD_TOKEN")
}

// Deploying with a key ID Hetzner can't take must fail the call, not exit.
func TestHetznerDeploy_BadKeyIDIsAnError(t *testing.T) {
	_, err := (cloud.ProviderHetzner{}).Deploy(cloud.Vm{Name: "x", SSHKeyID: "not-a-number"})
	assert.Error(t, err)
}

// A provider without a capability says so with ErrUnsupported, which the
// CLIs turn into their own "not supported" message rather than an error.
func TestCapabilities_UnsupportedIsErrUnsupported(t *testing.T) {
	c := box.Wrap("fake", &fakeProvider{})
	_, err := c.Images()
	assert.ErrorIs(t, err, box.ErrUnsupported)
	_, err = c.Sizes()
	assert.ErrorIs(t, err, box.ErrUnsupported)
	_, err = c.Restart("web", cloud.RestartOptions{})
	assert.ErrorIs(t, err, box.ErrUnsupported)
	assert.ErrorIs(t, c.AuthorizeKey(cloud.Vm{Name: "web"}, "ssh-ed25519 AAAA"), box.ErrUnsupported)
	assert.False(t, c.CanRestart())
	assert.False(t, c.Tunneled())
}

// Dial on a provider whose VMs have addresses goes straight to the VM's
// IP, looked up by name: that's what lets ssh-proxy and port-forward
// work on every provider, not only boxes.
func TestDial_DirectLooksUpTheIP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	go func() {
		if conn, err := ln.Accept(); err == nil {
			_, _ = conn.Write([]byte("SSH-2.0-fake\r\n"))
			_ = conn.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	p := &fakeProvider{vms: []cloud.Vm{{Name: "web", IP: "127.0.0.1"}}}

	conn, err := box.Wrap("fake", p).Dial(context.Background(), cloud.Vm{Name: "web"}, port)
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	got, err := io.ReadAll(conn)
	require.NoError(t, err)
	assert.Equal(t, "SSH-2.0-fake\r\n", string(got))
}

// A stopped openshell sandbox or boxes VM is listed with status "paused";
// counting it as running sends callers to ssh into a box that isn't up
// instead of resuming it.
func TestList_PausedStatusOfTheProvider(t *testing.T) {
	for _, id := range []string{"openshell", "boxes"} {
		p := &fakeProvider{vms: []cloud.Vm{{Name: "web", Status: "paused"}, {Name: "api", Status: "running"}}}
		running, paused, err := box.Wrap(id, p).List()
		require.NoError(t, err)
		assert.Equal(t, []string{"api"}, names(running), id)
		assert.Equal(t, []string{"web"}, names(paused), id)
	}
}

// A stopped AWS instance was paused before the declarations took over,
// and must stay so: resume is how it comes back.
func TestList_StoppedAWSIsPaused(t *testing.T) {
	p := &fakeProvider{vms: []cloud.Vm{{Name: "web", Status: "stopped"}}}
	running, paused, err := box.Wrap("aws", p).List()
	require.NoError(t, err)
	assert.Empty(t, running.List)
	assert.Equal(t, []string{"web"}, names(paused))
}

// Outside openshell and boxes, moving classification to the declarations
// must not move any VM between running and paused: each status a provider
// emits lands where PausedStatus put it.
func TestList_DeclaredStatusesMatchPausedStatus(t *testing.T) {
	emitted := map[string][]string{
		"azure":   {"VM deallocated", "VM running"},
		"gcp":     {"TERMINATED", "RUNNING"},
		"hetzner": {"off", "running"},
		"ovh":     {"SHELVED", "SHELVED_OFFLOADED", "ACTIVE"},
		"ac":      {"stopped", "running"},
		"aws":     {"stopped", "running"},
		"fc":      {"running", "dead"},
		"ch":      {"running", "dead"},
		"static":  {"imported"},
	}
	for id, statuses := range emitted {
		for _, s := range statuses {
			p := &fakeProvider{vms: []cloud.Vm{{Name: "web", Status: s}}}
			_, paused, err := box.Wrap(id, p).List()
			require.NoError(t, err)
			assert.Equal(t, box.PausedStatus(s), len(paused.List) == 1, "%s %q", id, s)
		}
	}
}

// gcp's Deploy reads the machine type from gcp.type, not the Vm: a size
// asked for has to land there, or the VM silently gets the default.
func TestWithSizeAndImage_GCPSizeGoesToConfig(t *testing.T) {
	t.Cleanup(func() { viper.Set("gcp.type", nil) })
	_, err := box.Wrap("gcp", &fakeProvider{}).WithSizeAndImage(cloud.Vm{Name: "web"}, "e2-small", "")
	require.NoError(t, err)
	assert.Equal(t, "e2-small", viper.GetString("gcp.type"))
}

// hetzner takes the size off the Vm; writing a config key too would leak
// one box's size into every later create in the process.
func TestWithSizeAndImage_HetznerSizeOnTheVm(t *testing.T) {
	t.Cleanup(func() { viper.Set("hetzner.vm.type", nil) })
	vm, err := box.Wrap("hetzner", &fakeProvider{}).WithSizeAndImage(cloud.Vm{Name: "web"}, "cx22", "")
	require.NoError(t, err)
	assert.Equal(t, "cx22", vm.Type)
	assert.False(t, viper.IsSet("hetzner.vm.type"), "no config key is written")
}

// A size or image the provider can't take used to be dropped without a
// word, so the caller got a box unlike the one asked for. It must fail,
// say which provider and value, and be ErrUnsupported so callers can tell
// it from a provider failure -- before any config key is written.
func TestWithSizeAndImage_UnsupportedFails(t *testing.T) {
	t.Cleanup(func() {
		viper.Set("gcp.type", nil)
		viper.Set("azure.vm.image", nil)
	})
	for _, tc := range []struct{ id, size, image, named string }{
		{"gcp", "e2-small", "debian-12", "debian-12"},
		{"azure", "", "ubuntu-24.04", "ubuntu-24.04"},
		{"openshell", "large", "", "large"},
		{"static", "large", "", "large"},
	} {
		_, err := box.Wrap(tc.id, &fakeProvider{}).WithSizeAndImage(cloud.Vm{Name: "web"}, tc.size, tc.image)
		require.ErrorIs(t, err, box.ErrUnsupported, tc.id)
		assert.ErrorContains(t, err, tc.id)
		assert.ErrorContains(t, err, tc.named)
	}
	assert.False(t, viper.IsSet("gcp.type"), "the gcp size isn't applied when its image fails")
	assert.False(t, viper.IsSet("azure.vm.image"))
}

// No size or image asked for means the provider's defaults: nothing on the
// Vm, no config written, no error even where choosing one is unsupported.
func TestWithSizeAndImage_EmptyChangesNothing(t *testing.T) {
	for _, id := range box.Providers {
		in := cloud.Vm{Name: "web"}
		vm, err := box.Wrap(id, &fakeProvider{}).WithSizeAndImage(in, "", "")
		require.NoError(t, err, id)
		assert.Equal(t, in, vm, id)
	}
	assert.False(t, viper.IsSet("gcp.type"))
	assert.False(t, viper.IsSet("azure.vm.type"))
	assert.False(t, viper.IsSet("aws.vm.image"))
}

// box.Wrap takes ids with no declaration (tests' fakes, callers' own
// providers); they keep the behavior they had: PausedStatus, the fc/ch
// dead rule on the VM's provider, and size and image on the Vm.
func TestUndeclaredProviderKeepsOldBehavior(t *testing.T) {
	p := &fakeProvider{vms: []cloud.Vm{
		{Name: "a", Status: "stopped"}, {Name: "b", Status: "paused"}, {Name: "c", Status: "TERMINATED"},
	}}
	c := box.Wrap("fake", p)
	running, paused, err := c.List()
	require.NoError(t, err)
	assert.Equal(t, []string{"b"}, names(running))
	assert.Equal(t, []string{"a", "c"}, names(paused))

	assert.True(t, c.IsDead(cloud.Vm{Provider: "fc", Status: "dead"}))
	assert.True(t, c.IsDead(cloud.Vm{Provider: "ch", Status: "dead"}))
	assert.False(t, c.IsDead(cloud.Vm{Provider: "aws", Status: "dead"}))

	vm, err := c.WithSizeAndImage(cloud.Vm{Name: "web"}, "big", "img")
	require.NoError(t, err)
	assert.Equal(t, "big", vm.Type)
	assert.Equal(t, "img", vm.Image)
}

// Only providers that report dead VMs (fc, ch) have one Create replaces;
// elsewhere a "dead" status is the provider's own and the name is taken.
func TestIsDead_FromTheDeclaration(t *testing.T) {
	dead := cloud.Vm{Name: "web", Status: "dead"}
	assert.True(t, box.Wrap("fc", &fakeProvider{}).IsDead(dead))
	assert.True(t, box.Wrap("ch", &fakeProvider{}).IsDead(dead))
	assert.False(t, box.Wrap("aws", &fakeProvider{}).IsDead(dead))
	assert.False(t, box.Wrap("fc", &fakeProvider{}).IsDead(cloud.Vm{Name: "web", Status: "running"}))
}
