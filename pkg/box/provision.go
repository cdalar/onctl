package box

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"time"

	"github.com/cdalar/onctl/pkg/cloud"
)

// Transfer is one file or directory copy between this machine and a VM.
type Transfer struct {
	Local, Remote string
}

// Setup is what Provision does to a VM once Create has it, in this order:
// wait until it's ready, Uploads, ApplyFiles, then Downloads.
type Setup struct {
	// ReadyTimeout is how long to wait for the VM: for cloud-init to
	// finish where the provider runs it, else for ssh. 0 skips the wait.
	ReadyTimeout time.Duration
	Uploads      []Transfer
	// ApplyFiles are scripts run on the VM as root, each in its own apply
	// dir (Conn.Apply), with Vars (NAME=value) in their environment.
	ApplyFiles []string
	Vars       []string
	Downloads  []Transfer
	// Out gets the apply files' output; nil discards it.
	Out io.Writer
	// Progress, when set, hears each step start (Done false) and end.
	Progress func(Step)
	// UploadProgress, when set, hears an upload's bytes copied so far.
	UploadProgress func(t Transfer, current, total int64)
}

// StepKind is a part of Provision.
type StepKind string

const (
	StepReady    StepKind = "ready"
	StepUpload   StepKind = "upload"
	StepApply    StepKind = "apply"
	StepDownload StepKind = "download"
)

// Step is one part of Provision starting or ending.
type Step struct {
	Kind StepKind
	// Item is the VM's name, the apply file or the transfer's local path.
	Item     string
	Transfer Transfer
	Done     bool
	// Err is a finished step's failure.
	Err error
}

// cloudInitProviders are the providers whose VMs run cloud-init, so
// ready means cloud-init finished; elsewhere it means ssh answers.
var cloudInitProviders = map[string]bool{"aws": true, "azure": true, "gcp": true, "hetzner": true, "ovh": true}

// CheckSetup is what Create and Provision would refuse for vm and s on
// this provider, before anything is made: an image where it can't be
// chosen, an fc/ch microVM on a host without KVM, files for an OpenShell
// sandbox.
func (c *Client) CheckSetup(vm cloud.Vm, s Setup) error {
	if vm.Image != "" {
		// An id with no declared row gets the zero row: the image on the Vm,
		// as WithSizeAndImage has it.
		if caps, _ := cloud.CapabilitiesOf(c.id); caps.Image.Value.Kind == cloud.Unsupported {
			return fmt.Errorf("an image can only be chosen on the %s providers (this is %s)", strings.Join(imageProviders(), ", "), c.id)
		}
	}
	if err := LocalVMMCheck(c.id, runtime.GOOS); err != nil {
		return err
	}
	if c.id == "openshell" && (len(s.ApplyFiles) > 0 || len(s.Uploads) > 0 || len(s.Downloads) > 0 || vm.CloudInitFile != "") {
		return cloud.ErrOpenShellApplyFiles
	}
	return nil
}

// Provision does s to the VM conn reaches. Not becoming ready ends it
// with that error; any other step's failure is reported (Step.Err) and
// the rest still run, and all of them come back joined.
func (c *Client) Provision(conn *Conn, s Setup) error {
	report := func(st Step) {
		if s.Progress != nil {
			s.Progress(st)
		}
	}
	out := s.Out
	if out == nil {
		out = io.Discard
	}
	var errs []error
	step := func(st Step, f func() error) {
		report(st)
		st.Done, st.Err = true, f()
		if st.Err != nil {
			errs = append(errs, fmt.Errorf("%s %s: %w", st.Kind, st.Item, st.Err))
		}
		report(st)
	}

	vm := conn.VM()
	if s.ReadyTimeout > 0 {
		ready := Step{Kind: StepReady, Item: vm.Name}
		report(ready)
		if cloudInitProviders[c.id] {
			ready.Err = conn.WaitForCloudInit(s.ReadyTimeout)
		} else {
			ready.Err = conn.WaitForSSH(s.ReadyTimeout)
		}
		ready.Done = true
		report(ready)
		if ready.Err != nil {
			return errors.Join(append(errs, ready.Err)...)
		}
	}
	for _, t := range s.Uploads {
		var progress func(current, total int64)
		if s.UploadProgress != nil {
			progress = func(current, total int64) { s.UploadProgress(t, current, total) }
		}
		step(Step{Kind: StepUpload, Item: t.Local, Transfer: t}, func() error {
			return conn.Upload(t.Local, t.Remote, progress)
		})
	}
	for _, f := range s.ApplyFiles {
		step(Step{Kind: StepApply, Item: f}, func() error {
			return conn.Apply(f, s.Vars, out)
		})
	}
	if len(s.Downloads) > 0 {
		if err := conn.Open(); err != nil {
			return errors.Join(append(errs, err)...)
		}
	}
	for _, t := range s.Downloads {
		step(Step{Kind: StepDownload, Item: t.Remote, Transfer: t}, func() error {
			return conn.Download(t.Remote, t.Local)
		})
	}
	return errors.Join(errs...)
}

// LocalVMMCheck refuses an fc or ch VM on a host that can't run one;
// the tui also asks it before fc or ch can be picked as the provider.
// Firecracker and Cloud Hypervisor are KVM virtual machine monitors, so
// they run on Linux only; without this a create on a Mac gets as far as
// preparing the rootfs and fails on a missing debugfs, which reads as
// "install e2fsprogs" when no package would make it work.
func LocalVMMCheck(id, goos string) error {
	caps, err := cloud.CapabilitiesOf(id)
	if err != nil || caps.HostOS.Value != "linux" || goos == "linux" {
		return nil
	}
	hint := ""
	if goos == "darwin" {
		hint = "; on a Mac, use -p ac (Apple containers)"
	}
	return fmt.Errorf("the %s provider runs microVMs on KVM, so it needs a Linux host (this is %s): run onctl there%s", id, goos, hint)
}

// imageProviders are the providers whose Create takes an image, as the
// capability matrix declares them.
func imageProviders() []string {
	var ids []string
	for _, caps := range cloud.Matrix() {
		if caps.Image.Value.Kind != cloud.Unsupported {
			ids = append(ids, caps.Provider)
		}
	}
	return ids
}
