// Package vm is run.Boxes for a VM of any provider but the boxes
// service, through pkg/box: apart from pkg/run, as it links every
// provider's SDK.
package vm

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/cdalar/onctl/pkg/run"
)

// Boxes is VMs of any provider through pkg/box, reached over plain ssh
// at their address with the key they were made with. Everything on a VM
// runs as root, like on a box, so the project goes to the same absolute
// path and the box-side scripts stay the same: where the provider's user
// isn't root (aws's ubuntu, gcp, azure), Open's first connection uses
// that user to let root in with the same key.
type Boxes struct {
	Client *box.Client
	// User is the provider's login user; "" is root.
	User string
	// PublicKey and PrivateKey are the key pair's files.
	PublicKey, PrivateKey string
	// ReadyTimeout is how long a VM has to answer ssh.
	ReadyTimeout time.Duration
	// Where is where the VM is, for the progress line Open prints when it
	// makes one ("in the cloud on Hetzner Cloud").
	Where string
	// Progress gets the lines a CLI prints as it goes; Stderr is the SSH's.
	// Nil for none.
	Progress, Stderr io.Writer
}

// SSHPoll is how often a booting VM is tried. A variable so a test needn't
// wait.
var SSHPoll = 3 * time.Second

// minDiskMiB is the least disk a new box gets where its image sets the
// size (fc): the published agent images are 4 GiB, which a build or an
// npm install fills. The disk is sparse, so the room costs the host
// nothing until the box writes to it.
const minDiskMiB = 16 << 10

// hostOS is this machine's OS; tests set it.
var hostOS = runtime.GOOS

// Open finds or creates the VM and returns root ssh to it, once it
// answers.
func (v *Boxes) Open(ctx context.Context, name string, spec run.BoxSpec, create bool) (*run.SSH, bool, error) {
	id := v.Client.ID()
	vm, created, err := v.ensure(ctx, name, spec, create)
	if err != nil {
		return nil, false, err
	}
	if vm.IP == "" {
		return nil, false, fmt.Errorf("%s has no address to ssh to", name)
	}
	user := v.User
	if user == "" {
		user = "root"
	}
	port := vm.SSHPort
	if port == 0 {
		port = 22
	}
	ssh, err := v.ssh(name, user, vm.IP, port)
	if err != nil {
		return nil, false, err
	}
	if err := v.waitSSH(ctx, ssh); err != nil {
		return nil, false, err
	}
	if user == "root" {
		v.syncClock(ctx, ssh)
		return ssh, created, nil
	}
	// The provider's user gets root in with the same key, then it's root
	// from here on.
	pub, err := os.ReadFile(v.PublicKey)
	if err != nil {
		ssh.Close()
		return nil, false, err
	}
	err = ssh.Run(ctx, run.RootLoginScript(strings.TrimSpace(string(pub))), nil)
	ssh.Close()
	if err != nil {
		return nil, false, fmt.Errorf("letting root in on %s as %s: %w", name, user, err)
	}
	root, err := v.ssh(name, "root", vm.IP, port)
	if err != nil {
		return nil, false, err
	}
	if err := root.Probe(ctx); err != nil {
		root.Close()
		return nil, false, fmt.Errorf("can't ssh into %s as root after enabling it (%s allows key logins for root?); set %s.vm.username to root in onctl.yaml, or allow PermitRootLogin prohibit-password there", name, id, id)
	}
	v.syncClock(ctx, root)
	return root, created, nil
}

// syncClock sets the VM's clock to this machine's where a pause keeps the
// memory: the clock stopped with it, and a VM a day behind refuses TLS
// certificates and dates its commits yesterday. Checked at every open, not
// only one that resumes the VM: onctl resume does that without ssh.
func (v *Boxes) syncClock(ctx context.Context, ssh *run.SSH) {
	caps, err := cloud.CapabilitiesOf(v.Client.ID())
	if err != nil || caps.Pause.Value != cloud.PauseSnapshotMemory {
		return
	}
	if err := ssh.Run(ctx, clockScript(time.Now()), nil); err != nil {
		say(v.Progress, "warning: couldn't set %s's clock: %v", ssh.Name, err)
	}
}

// clockScript sets the clock to now when it's more than a few seconds off.
func clockScript(now time.Time) string {
	return fmt.Sprintf(`d=$(( %d - $(date +%%s) )); [ "${d#-}" -lt 5 ] || date -s @%d >/dev/null`, now.Unix(), now.Unix())
}

func (v *Boxes) ssh(name, user, host string, port int) (*run.SSH, error) {
	ssh, err := run.NewVMSSH(name, user, host, port, v.PrivateKey)
	if err != nil {
		return nil, err
	}
	ssh.Stderr = v.Stderr
	return ssh, nil
}

// ensure returns the provider's VM named name: the existing one, a paused
// one resumed, or -- when create is set -- a new one from spec, where it
// says, else the provider's configured defaults.
func (v *Boxes) ensure(ctx context.Context, name string, spec run.BoxSpec, create bool) (vm cloud.Vm, created bool, err error) {
	// Stopped VMs some providers list with the running ones (by the
	// statuses they declare) are in paused, beside Hetzner-style
	// snapshots: they have no address until resumed.
	running, paused, err := v.Client.List()
	if err != nil {
		return cloud.Vm{}, false, err
	}
	for _, vm := range running.List {
		// A dead record (a local VMM process that died out of band) is
		// replaced: Create makes a new one in its place, as onctl create does
		// -- unless its disk is wanted (spec.Restart).
		if vm.Name == name && v.Client.IsDead(vm) && spec.Restart {
			if err := unconfined(vm, spec); err != nil {
				return cloud.Vm{}, false, err
			}
			vm, err := v.restart(name)
			return vm, false, err
		}
		if vm.Name == name && !v.Client.IsDead(vm) {
			return vm, false, unconfined(vm, spec)
		}
	}
	keyID, err := v.Client.AddSSHKey(v.PublicKey)
	if err != nil {
		return cloud.Vm{}, false, err
	}
	for _, vm := range paused.List {
		if vm.Name == name {
			if err := unconfined(vm, spec); err != nil {
				return cloud.Vm{}, false, err
			}
			say(v.Progress, "Resuming %s...", name)
			vm, err := v.Client.Resume(name, keyID)
			if err != nil {
				return cloud.Vm{}, false, fmt.Errorf("resuming %s: %w", name, err)
			}
			return vm, false, nil
		}
	}
	if !create {
		return cloud.Vm{}, false, run.ErrNoBox
	}
	// -p fc on a Mac: refused here, as onctl create refuses it, not
	// partway through making the VM.
	if err := box.LocalVMMCheck(v.Client.ID(), hostOS); err != nil {
		return cloud.Vm{}, false, err
	}
	// Where the provider reads them: on the Vm or in its config. One it
	// can't take fails here, before anything is made.
	want, err := v.Client.WithSizeAndImage(cloud.Vm{Name: name, SSHKeyID: keyID, SSHPort: 22}, spec.Size, spec.Image)
	if err != nil {
		return cloud.Vm{}, false, err
	}
	want.MinDiskMiB = minDiskMiB
	want.EgressProxy, want.EgressAllow, want.EgressSecrets = spec.EgressProxy, spec.EgressAllow, spec.EgressSecrets
	if err := v.waitForRoom(ctx, want); err != nil {
		return cloud.Vm{}, false, err
	}
	say(v.Progress, "Creating %s %s...", name, v.Where)
	vm, err = v.Client.Create(want)
	if err != nil {
		return cloud.Vm{}, false, fmt.Errorf("creating %s: %w", name, err)
	}
	return vm, true, nil
}

// restart boots the dead VM named name from its own disk.
func (v *Boxes) restart(name string) (cloud.Vm, error) {
	if !v.Client.CanRestart() {
		return cloud.Vm{}, fmt.Errorf("%s isn't running, and %s can't start it again from its disk", name, v.Client.ID())
	}
	say(v.Progress, "Starting %s again from its disk...", name)
	vm, err := v.Client.Restart(name, cloud.RestartOptions{})
	if err != nil {
		return cloud.Vm{}, fmt.Errorf("starting %s again: %w", name, err)
	}
	if vm.EgressCut {
		say(v.Progress, "warning: %s has no network: the host's sandbox-proxy refuses it", name)
	}
	return vm, nil
}

// unconfined refuses a VM that's there for a run that asks for the egress
// proxy when the VM was made without it: the run would get open egress.
func unconfined(vm cloud.Vm, spec run.BoxSpec) error {
	if spec.EgressProxy && !vm.EgressProxy {
		return fmt.Errorf("%s was made without the egress proxy -- destroy it, or use another box", vm.Name)
	}
	return nil
}

// waitSSH tries ssh to the VM until it answers or ReadyTimeout passes: a
// VM just created or resumed may still be booting.
func (v *Boxes) waitSSH(ctx context.Context, ssh *run.SSH) error {
	if ssh.Probe(ctx) == nil {
		return nil
	}
	say(v.Progress, "Waiting for ssh on %s (%s)...", ssh.Name, ssh.Host)
	deadline := time.Now().Add(v.ReadyTimeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(SSHPoll):
		}
		if ssh.Probe(ctx) == nil {
			return nil
		}
	}
	return fmt.Errorf("%s didn't answer ssh at %s within %s", ssh.Name, ssh.Host, v.ReadyTimeout)
}

func (v *Boxes) Destroy(_ context.Context, name string) error {
	return v.Client.Destroy(name)
}

// List is the provider's VMs, running and paused, with their status in
// lower case ("running" for one a run can reach).
func (v *Boxes) List(context.Context) ([]run.BoxInfo, error) {
	running, paused, err := v.Client.List()
	if err != nil {
		return nil, err
	}
	var out []run.BoxInfo
	for _, vm := range running.List {
		out = append(out, run.BoxInfo{Name: vm.Name, State: strings.ToLower(vm.Status)})
	}
	for _, vm := range paused.List {
		// Each provider has its own word for it (stopped, off, ...).
		out = append(out, run.BoxInfo{Name: vm.Name, State: run.Paused})
	}
	return out, nil
}

// Provider is the VMs' provider ID, for what a run says about them.
func (v *Boxes) Provider() string { return v.Client.ID() }

// say writes a progress line to w; nil w says nothing.
func say(w io.Writer, format string, args ...any) {
	if w != nil {
		_, _ = fmt.Fprintf(w, format+"\n", args...)
	}
}
