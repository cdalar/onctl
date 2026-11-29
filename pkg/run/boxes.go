package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/cdalar/onctl/internal/providerboxes"
	"github.com/cdalar/onctl/pkg/box"
	"github.com/cdalar/onctl/pkg/cloud"
	"github.com/spf13/viper"
)

// Boxes is where a run's box comes from: the boxes service
// (ServiceBoxes), or any other provider through pkg/box (VMBoxes).
type Boxes interface {
	// Open finds the box named name, resuming it if it's paused, or makes
	// it from spec when create is set, and returns root ssh to it, with
	// created reporting whether it was made now. With create unset, a box
	// that isn't there is ErrNoBox.
	Open(ctx context.Context, name string, spec BoxSpec, create bool) (ssh *SSH, created bool, err error)
	// Destroy deletes the box named name.
	Destroy(ctx context.Context, name string) error
	// List is every box there, with its state: "running" for one a run
	// can reach.
	List(ctx context.Context) ([]BoxInfo, error)
}

// BoxSpec is what a box is made from, and for a boxes box its idle TTL.
type BoxSpec struct {
	// Image and Size are the provider's; "" for its default.
	Image, Size string
	// IdleTTL is set on a boxes box when it's created, and on one that's
	// there when SetIdleTTL is too. 0 leaves the service's. VMs aren't
	// paused on their own, so they have none.
	IdleTTL    time.Duration
	SetIdleTTL bool
}

// BoxInfo is a box as Boxes.List reports it.
type BoxInfo struct {
	Name, State string
}

// ErrNoBox: Open found no box of that name, and wasn't asked to make one.
var ErrNoBox = errors.New("no such box")

// --- the boxes service -----------------------------------------------------

// ServiceBoxes is boxes boxes, reached as root through `onctl ssh-proxy`
// with onctl's own key (EnsureKey), which Open authorizes on each.
type ServiceBoxes struct {
	Client *providerboxes.Client
	// ProxyBin is the onctl binary ssh runs `ssh-proxy` from.
	ProxyBin string
	// ReadyTimeout is how long a box made or resumed has to become ready.
	ReadyTimeout time.Duration
	// Where is where the box is, for the progress line Open prints when it
	// makes one ("on the boxes service").
	Where string
	// Progress gets the lines a CLI prints as it goes, and warnings; Stderr
	// is the SSH's. Nil for none.
	Progress, Stderr io.Writer
}

// NewServiceBoxes is ServiceBoxes for the boxes API at apiURL with token,
// and this binary as the ssh proxy.
func NewServiceBoxes(apiURL, token string) (*ServiceBoxes, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return &ServiceBoxes{Client: providerboxes.New(apiURL, token), ProxyBin: self, ReadyTimeout: 3 * time.Minute}, nil
}

// Open resumes or creates the box, sets its idle TTL (see BoxSpec), and
// authorizes onctl's key on it.
func (s *ServiceBoxes) Open(ctx context.Context, name string, spec BoxSpec, create bool) (*SSH, bool, error) {
	created, err := s.ensure(ctx, name, spec, create)
	if err != nil {
		return nil, false, err
	}
	if (created || spec.SetIdleTTL) && spec.IdleTTL != 0 {
		if _, err := s.Client.SetIdleTTL(ctx, name, spec.IdleTTL); err != nil {
			say(s.Progress, "warning: couldn't set %s's idle TTL: %v", name, err)
		}
	}
	key, err := EnsureKey()
	if err != nil {
		return nil, false, err
	}
	if err := AuthorizeKey(ctx, s.Client, name, key); err != nil {
		return nil, false, err
	}
	ssh, err := NewBoxSSH(name, key, s.ProxyBin)
	if err != nil {
		return nil, false, err
	}
	ssh.Stderr = s.Stderr
	return ssh, created, nil
}

// ensure resumes name if it exists, or creates it when create is set,
// and waits for it to be ready.
func (s *ServiceBoxes) ensure(ctx context.Context, name string, spec BoxSpec, create bool) (created bool, err error) {
	vms, err := s.Client.List(ctx)
	if err != nil {
		return false, err
	}
	for _, vm := range vms {
		if vm.Name == name {
			return false, s.running(ctx, vm)
		}
	}
	if !create {
		return false, ErrNoBox
	}
	say(s.Progress, "Creating %s %s (%s, %s)...", name, s.Where, spec.Image, spec.Size)
	if _, err := s.Client.Create(ctx, name, spec.Image, spec.Size); err != nil {
		return false, fmt.Errorf("creating %s: %w", name, err)
	}
	_, err = s.Client.WaitReady(ctx, name, s.ReadyTimeout)
	return true, err
}

// running resumes vm if it's paused and waits for it to be ready; a ready
// one returns at once.
func (s *ServiceBoxes) running(ctx context.Context, vm providerboxes.VM) error {
	switch vm.State {
	case "running":
		if vm.Ready {
			return nil
		}
	case "paused":
		say(s.Progress, "Resuming %s...", vm.Name)
		if _, err := s.Client.Resume(ctx, vm.Name); err != nil {
			return fmt.Errorf("resuming %s: %w", vm.Name, err)
		}
	default:
		return fmt.Errorf("%s is %s", vm.Name, vm.State)
	}
	_, err := s.Client.WaitReady(ctx, vm.Name, s.ReadyTimeout)
	return err
}

func (s *ServiceBoxes) Destroy(ctx context.Context, name string) error {
	return s.Client.Destroy(ctx, name)
}

func (s *ServiceBoxes) List(ctx context.Context) ([]BoxInfo, error) {
	vms, err := s.Client.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []BoxInfo
	for _, vm := range vms {
		out = append(out, BoxInfo{Name: vm.Name, State: vm.State})
	}
	return out, nil
}

// --- a VM of any other provider -------------------------------------------

// VMBoxes is VMs of any provider through pkg/box, reached over plain ssh
// at their address with the key they were made with. Everything on a VM
// runs as root, like on a box, so the project goes to the same absolute
// path and the box-side scripts stay the same: where the provider's user
// isn't root (aws's ubuntu, gcp, azure), Open's first connection uses
// that user to let root in with the same key.
type VMBoxes struct {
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

// Open finds or creates the VM and returns root ssh to it, once it
// answers.
func (v *VMBoxes) Open(ctx context.Context, name string, spec BoxSpec, create bool) (*SSH, bool, error) {
	id := v.Client.ID()
	vm, created, err := v.ensure(name, spec, create)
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
		return ssh, created, nil
	}
	// The provider's user gets root in with the same key, then it's root
	// from here on.
	pub, err := os.ReadFile(v.PublicKey)
	if err != nil {
		ssh.Close()
		return nil, false, err
	}
	err = ssh.Run(ctx, RootLoginScript(strings.TrimSpace(string(pub))), nil)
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
	return root, created, nil
}

func (v *VMBoxes) ssh(name, user, host string, port int) (*SSH, error) {
	ssh, err := NewVMSSH(name, user, host, port, v.PrivateKey)
	if err != nil {
		return nil, err
	}
	ssh.Stderr = v.Stderr
	return ssh, nil
}

// ensure returns the provider's VM named name: the existing one, a paused
// one resumed, or -- when create is set -- a new one from spec, where it
// says, else the provider's configured defaults.
func (v *VMBoxes) ensure(name string, spec BoxSpec, create bool) (vm cloud.Vm, created bool, err error) {
	// Stopped VMs some providers (ac, aws) list with the running ones are
	// in paused, beside Hetzner-style snapshots: they have no address
	// until resumed.
	running, paused, err := v.Client.List()
	if err != nil {
		return cloud.Vm{}, false, err
	}
	for _, vm := range running.List {
		// A "dead" fc/ch record is a VMM process that died out of band;
		// Create makes a new one in its place (as onctl create does).
		if vm.Name == name && vm.Status != "dead" {
			return vm, false, nil
		}
	}
	keyID, err := v.Client.AddSSHKey(v.PublicKey)
	if err != nil {
		return cloud.Vm{}, false, err
	}
	for _, vm := range paused.List {
		if vm.Name == name {
			say(v.Progress, "Resuming %s...", name)
			vm, err := v.Client.Resume(name, keyID)
			if err != nil {
				return cloud.Vm{}, false, fmt.Errorf("resuming %s: %w", name, err)
			}
			return vm, false, nil
		}
	}
	if !create {
		return cloud.Vm{}, false, ErrNoBox
	}
	want := cloud.Vm{Name: name, SSHKeyID: keyID, SSHPort: 22, Type: spec.Size, Image: spec.Image}
	// Some providers read these from the config rather than the Vm.
	if spec.Size != "" {
		viper.Set(v.Client.ID()+".vm.type", spec.Size)
	}
	if spec.Image != "" {
		viper.Set(v.Client.ID()+".vm.image", spec.Image)
	}
	say(v.Progress, "Creating %s %s...", name, v.Where)
	vm, err = v.Client.Create(want)
	if err != nil {
		return cloud.Vm{}, false, fmt.Errorf("creating %s: %w", name, err)
	}
	return vm, true, nil
}

// waitSSH tries ssh to the VM until it answers or ReadyTimeout passes: a
// VM just created or resumed may still be booting.
func (v *VMBoxes) waitSSH(ctx context.Context, ssh *SSH) error {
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

func (v *VMBoxes) Destroy(_ context.Context, name string) error {
	return v.Client.Destroy(name)
}

// List is the provider's VMs, running and paused, with their status in
// lower case ("running" for one a run can reach).
func (v *VMBoxes) List(context.Context) ([]BoxInfo, error) {
	running, paused, err := v.Client.List()
	if err != nil {
		return nil, err
	}
	var out []BoxInfo
	for _, vm := range append(running.List, paused.List...) {
		out = append(out, BoxInfo{Name: vm.Name, State: strings.ToLower(vm.Status)})
	}
	return out, nil
}
