package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/cdalar/onctl/pkg/boxesapi"
)

// Boxes is where a run's box comes from: the boxes service
// (ServiceBoxes), or any other provider through pkg/box (vm.Boxes, in
// pkg/run/vm, so a program that only uses the service doesn't link every
// provider's SDK).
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
	// Restart boots a dead VM again from its own disk, where the provider
	// can, instead of making a new one in its place: for a run that
	// continues what is on that disk.
	Restart bool
	// Labels go on a boxes box when it's created (RunLabels): how the
	// server, and Runs, tell what runs there. VMs have none.
	Labels map[string]string
	// EgressProxy makes a new VM reach only the host's sandbox-proxy, with
	// EgressAllow and EgressSecrets for its policy (cloud.Vm's fields of
	// the same names); only fc has it. A VM that's there keeps the policy
	// it was made with, and one made without the proxy isn't used.
	EgressProxy   bool
	EgressAllow   []map[string]any
	EgressSecrets map[string]string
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
	Client *boxesapi.Client
	// Proxy is the shell command ssh reaches a box through, with the
	// box's name after it: an onctl binary's `ssh-proxy -p boxes`.
	Proxy string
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
	return &ServiceBoxes{Client: boxesapi.New(apiURL, token), Proxy: ShellQuote(self) + " ssh-proxy -p boxes", ReadyTimeout: 3 * time.Minute}, nil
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
	ssh, err := NewBoxSSH(name, key, s.Proxy)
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
	if _, err := s.Client.Create(ctx, name, "", spec.Image, spec.Size, spec.Labels); err != nil {
		return false, fmt.Errorf("creating %s: %w", name, err)
	}
	_, err = s.Client.WaitReady(ctx, name, s.ReadyTimeout)
	return true, err
}

// running resumes vm if it's paused and waits for it to be ready; a ready
// one returns at once.
func (s *ServiceBoxes) running(ctx context.Context, vm boxesapi.VM) error {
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
